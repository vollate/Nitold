// Package app owns the runtime connections, auth invalidation subscriber and HTTP lifecycle.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/cache"
	"nitold/internal/catalog"
	"nitold/internal/categories"
	"nitold/internal/config"
	"nitold/internal/httpapi"
	"nitold/internal/importer/lrr"
	"nitold/internal/jobs"
	"nitold/internal/media"
	mediacache "nitold/internal/media/cache"
	"nitold/internal/media/render"
	"nitold/internal/media/scratch"
	"nitold/internal/media/source"
	"nitold/internal/media/worker"
	"nitold/internal/personal"
	"nitold/internal/plugins"
	"nitold/internal/search"
	"nitold/internal/storage/pg"
	"nitold/internal/tlsutil"
)

type App struct {
	TLS     *tlsutil.Reloader
	Pool    *pgxpool.Pool
	Redis   *cache.RedisClient
	Auth    *auth.Service
	Handler http.Handler
	stop    context.CancelFunc
	done    sync.WaitGroup
}

func runtimePool(ctx context.Context, c config.Config) (*pgxpool.Pool, error) {
	pool, err := pg.NewPool(ctx, c.DatabaseURL)
	if err != nil {
		return nil, err
	}
	var safe bool
	err = pool.QueryRow(ctx, `SELECT NOT pg_is_in_recovery()
        AND NOT (rolsuper OR rolbypassrls OR rolcreaterole OR rolcreatedb OR rolreplication)
        AND pg_has_role(current_user,'qi_app','USAGE') AND NOT pg_has_role(current_user,'migrator','MEMBER')
        FROM pg_roles WHERE rolname=current_user`).Scan(&safe)
	if err != nil || !safe {
		pool.Close()
		return nil, errors.New("runtime requires unprivileged qi_app login on migrated primary")
	}
	return pool, nil
}

// BootstrapAdmin is an offline CLI operation. In particular, never recover or
// evict files in a live server's single-owner derivative store from the CLI.
func BootstrapAdmin(ctx context.Context, c config.Config, login, name, password string) (auth.User, error) {
	pool, err := runtimePool(ctx, c)
	if err != nil {
		return auth.User{}, err
	}
	defer pool.Close()
	svc, err := auth.NewService(pool, c, nil)
	if err != nil {
		return auth.User{}, err
	}
	return svc.BootstrapAdmin(ctx, login, name, password)
}

// RecoverAdmin resets an existing admin's password via offline CLI and
// broadcasts a Redis authz invalidation if Redis is reachable.
func RecoverAdmin(ctx context.Context, c config.Config, login, password string) (auth.User, error) {
	pool, err := runtimePool(ctx, c)
	if err != nil {
		return auth.User{}, err
	}
	defer pool.Close()
	var inv auth.Invalidator
	if c.RedisURL != "" {
		if redis, err := cache.NewRedisClient(c.RedisURL, c.DeploymentID, c.RedisOpTimeout); err == nil {
			defer redis.Close()
			local := cache.NewAuthCache(c.AuthCacheTTL, redis)
			inv = cache.ContextInvalidator{Cache: local}
		}
	}
	svc, err := auth.NewService(pool, c, inv)
	if err != nil {
		return auth.User{}, err
	}
	return svc.RecoverAdmin(ctx, login, password)
}

func New(ctx context.Context, c config.Config) (*App, error) {
	var certificates *tlsutil.Reloader
	var err error
	// Validate certificates before acquiring connections or starting background work.
	if c.TLSCertFile != "" || c.TLSKeyFile != "" {
		certificates, err = tlsutil.NewReloader(c.TLSCertFile, c.TLSKeyFile)
		if err != nil {
			return nil, err
		}
	}
	pool, err := runtimePool(ctx, c)
	if err != nil {
		return nil, err
	}
	redis, err := cache.NewRedisClient(c.RedisURL, c.DeploymentID, c.RedisOpTimeout)
	if err != nil {
		pool.Close()
		return nil, err
	}
	local := cache.NewAuthCache(c.AuthCacheTTL, redis)
	svc, err := auth.NewService(pool, c, cache.ContextInvalidator{Cache: local})
	if err != nil {
		pool.Close()
		redis.Close()
		return nil, err
	}
	var renderer media.Renderer = render.PureGo{}
	if c.MediaEndpoint != "" {
		renderer, err = worker.NewClient(c.MediaEndpoint)
		if err != nil {
			pool.Close()
			redis.Close()
			return nil, err
		}
	}
	artifacts, err := mediacache.NewStore(c.CacheDir, c.CacheQuotaBytes, c.NodeID, redis)
	if err != nil {
		pool.Close()
		redis.Close()
		return nil, err
	}
	loader := authz.NewLoader(pool)
	if c.ScratchDir == "" {
		c.ScratchDir = filepath.Join(c.CacheDir, "scratch")
	}
	scratchStore, err := scratch.NewStore(c.ScratchDir, c.ScratchQuotaBytes)
	if err != nil {
		pool.Close()
		redis.Close()
		return nil, err
	}
	opener := source.NewOpener(scratchStore, c.PopplerBinDir)
	searcher := search.NewServiceWithCursorKey(pool, c.CursorKey)
	queue := jobs.NewStore(pool, redis)
	api := httpapi.API{
		TLS:        certificates,
		Catalog:    catalog.NewService(pool, loader, auth.ErrForbidden),
		Scanner:    catalog.NewScanner(pool, opener, c.LibraryRoot),
		Jobs:       queue,
		Categories: categories.NewService(pool, loader, searcher),
		Imports:    lrr.NewService(pool, c.LibraryRoot),
		Search:     searcher,
		Personal:   personal.NewService(pool, loader),
		Sources:    opener, Artifacts: artifacts, Renderer: renderer,
		Config: c, Pool: pool, Redis: redis, Cache: local, Auth: svc, ACL: loader,
		Limiter: cache.NewRateLimiter(redis, c.RateLimitKey),
	}
	api.Plugins = plugins.NewService(pool, loader, api.Catalog, c, queue)
	if err = api.Plugins.SeedBuiltins(ctx); err != nil {
		pool.Close()
		redis.Close()
		return nil, err
	}
	api.Plugins.Sources = opener
	api.Plugins.Renderer = renderer
	api.Plugins.AfterApply = func() { local.InvalidateAllPolicies(); _ = redis.Delete(context.Background(), redis.LabelsDictKey()) }
	api.Catalog.SetSharedCache(redis)
	api.Catalog.SetLibraryRoot(c.LibraryRoot)
	api.Catalog.SetDimensionProber(opener, c.LibraryRoot)
	api.Scanner.AfterPublish = func() {
		local.InvalidateAllPolicies()
		// A committed scan may have created a date_added label. Delete has
		// its own short Redis timeout even when the parent is cancelled.
		_ = redis.Delete(context.WithoutCancel(ctx), redis.LabelsDictKey())
	}
	api.Scanner.OnArchivesCreated = func(ctx context.Context, lib uuid.UUID, ids []uuid.UUID) {
		if err := api.Plugins.TriggerImported(ctx, lib, ids); err != nil {
			slog.Warn("trigger archive.imported plugins", "library_id", lib, "err", err)
		}
	}
	if c.WatchEnabled && c.LibraryRoot != "" {
		api.Watcher = catalog.NewWatcher(api.Scanner, c.WatchDebounce, c.WatchSyncInterval)
	}
	sub, stop := context.WithCancel(ctx)
	a := &App{TLS: certificates, Pool: pool, Redis: redis, Auth: svc, Handler: api.Router(), stop: stop}
	if api.Watcher != nil {
		a.done.Add(1)
		go func() {
			defer a.done.Done()
			if err := api.Watcher.Run(sub); err != nil {
				slog.Warn("filesystem watcher stopped", "err", err)
			}
		}()
	}
	runner := jobs.NewRunner(queue, c.JobWorkers)
	runner.SetLogRetention(c.LogRetention)
	runner.SetTrashPurge(c.RecycleBinRetention, func(ctx context.Context) (int, error) {
		n, err := api.Catalog.PurgeExpiredTrash(ctx, c.RecycleBinRetention)
		if n > 0 {
			local.InvalidateAllPolicies()
			_ = redis.Delete(context.WithoutCancel(ctx), redis.LabelsDictKey())
			api.LocationsClear()
		}
		return n, err
	})
	runner.RegisterLibraryScan(api.Scanner)
	runner.RegisterCoversGenerate(c.LibraryRoot, opener, artifacts, renderer)
	runner.Register(jobs.KindPluginBatch, api.Plugins.HandleBatch)
	a.done.Add(2)
	go func() { defer a.done.Done(); runner.Run(sub) }()
	go func() {
		defer a.done.Done()
		if c.RedisURL == "" {
			return
		}
		for sub.Err() == nil {
			_ = redis.SubscribeAuthz(sub, local)
			select {
			case <-sub.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}()
	return a, nil
}

func (a *App) Close() { a.stop(); a.done.Wait(); _ = a.Redis.Close(); a.Pool.Close() }

func Serve(ctx context.Context, c config.Config) error {
	if c.PublicBaseURL == "" && len(c.AllowedOrigins) == 0 {
		return errors.New("PUBLIC_BASE_URL or ALLOWED_ORIGINS required to validate Origin")
	}
	a, err := New(ctx, c)
	if err != nil {
		return err
	}
	defer a.Close()
	srv := &http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, Addr: c.HTTPAddr, Handler: a.Handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Minute, IdleTimeout: time.Minute}
	done := make(chan error, 1)
	if a.TLS != nil {
		srv.TLSConfig = a.TLS.TLSConfig()
		slog.Info("HTTPS enabled", "addr", srv.Addr)
		go func() { done <- srv.ListenAndServeTLS("", "") }()
	} else {
		go func() { done <- srv.ListenAndServe() }()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
			return err
		}
		err := <-done
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// ImportLabels is an offline, trusted CLI operation: never open a live server's disk caches.
func ImportLabels(ctx context.Context, c config.Config, login string, lib uuid.UUID, backup string, apply, includeCategories bool) (any, error) {
	pool, e := runtimePool(ctx, c)
	if e != nil {
		return nil, e
	}
	defer pool.Close()
	var id uuid.UUID
	e = pool.QueryRow(ctx, `SELECT id FROM qi.users WHERE role='admin' AND status='active' AND ($1='' OR login_key=$1) ORDER BY created_at,id LIMIT 1`, catalog.NormalizeKey(login)).Scan(&id)
	if e != nil {
		return nil, e
	}
	f, e := os.Open(backup)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	svc := lrr.NewService(pool, c.LibraryRoot)
	v, e := svc.Preview(ctx, id, lib, filepath.Base(backup), f)
	if e != nil {
		return nil, e
	}
	if !apply {
		return v, svc.DiscardPreview(ctx, id, v.RunID)
	}
	result, e := svc.Apply(ctx, id, v.RunID, lrr.ApplyOptions{SkipCategories: !includeCategories})
	if e == nil {
		redis, err := cache.NewRedisClient(c.RedisURL, c.DeploymentID, c.RedisOpTimeout)
		if err == nil {
			defer redis.Close()
			cache.NewAuthCache(c.AuthCacheTTL, redis).InvalidateAllPolicies()
			_ = redis.Delete(ctx, redis.LabelsDictKey())
		}
	}
	return result, e
}
