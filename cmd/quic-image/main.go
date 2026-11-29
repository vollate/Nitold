package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/google/uuid"
	"golang.org/x/term"

	"quic-image/internal/app"
	"quic-image/internal/config"
	"quic-image/internal/storage/pg"
)

func promptConfirmedPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("password prompt requires a TTY")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	p1, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		clear(p1)
		return "", err
	}
	defer clear(p1)

	fmt.Fprint(os.Stderr, "Confirm password: ")
	p2, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		clear(p2)
		return "", err
	}
	defer clear(p2)

	if !bytes.Equal(p1, p2) {
		return "", errors.New("passwords do not match")
	}
	return string(p1), nil
}

func run(ctx context.Context, args []string) error {
	usage := errors.New("usage: quic-image serve | migrate | import-labels --library UUID --backup FILE [--apply] [--import-categories] [--login ADMIN] | admin bootstrap --login KEY --name NAME [--password PASSWORD] | admin recover --login KEY [--password PASSWORD]")
	if len(args) == 0 {
		return usage
	}
	c, err := config.Load()
	if err != nil {
		return err
	}
	switch {
	case args[0] == "import-labels":
		f := flag.NewFlagSet("import-labels", flag.ContinueOnError)
		lib := f.String("library", "", "target library UUID")
		backup := f.String("backup", "", "backup.json")
		login := f.String("login", "", "active administrator")
		apply := f.Bool("apply", false, "apply the preview")
		cats := f.Bool("import-categories", false, "include supported categories")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		id, e := uuid.Parse(*lib)
		if e != nil || *backup == "" || f.NArg() != 0 {
			return usage
		}
		v, e := app.ImportLabels(ctx, c, *login, id, *backup, *apply, *cats)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	case len(args) == 1 && args[0] == "serve":
		return app.Serve(ctx, c)
	case len(args) == 1 && args[0] == "migrate":
		if err := pg.RunMigrations(ctx, c.MigratorDatabaseURL); err != nil {
			return err
		}
		fmt.Println("migrations up to date")
		return nil
	case len(args) >= 2 && args[0] == "admin" && args[1] == "bootstrap":
		f := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
		login := f.String("login", "", "login key")
		name := f.String("name", "", "display name")
		pw := f.String("password", "", "prefer the hidden TTY prompt")
		if err := f.Parse(args[2:]); err != nil {
			return err
		}
		if *login == "" || *name == "" || f.NArg() != 0 {
			return usage
		}
		if *pw == "" {
			*pw, err = promptConfirmedPassword()
			if err != nil {
				return err
			}
		}
		u, err := app.BootstrapAdmin(ctx, c, *login, *name, *pw)
		if err != nil {
			return err
		}
		fmt.Println("created admin", u.ID)
		return nil
	case len(args) >= 2 && args[0] == "admin" && args[1] == "recover":
		f := flag.NewFlagSet("recover", flag.ContinueOnError)
		login := f.String("login", "", "login key")
		pw := f.String("password", "", "prefer the hidden TTY prompt")
		if err := f.Parse(args[2:]); err != nil {
			return err
		}
		if *login == "" || f.NArg() != 0 {
			return usage
		}
		if *pw == "" {
			*pw, err = promptConfirmedPassword()
			if err != nil {
				return err
			}
		}
		u, err := app.RecoverAdmin(ctx, c, *login, *pw)
		if err != nil {
			return err
		}
		fmt.Println("recovered admin", u.ID)
		return nil
	default:
		return usage
	}
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
