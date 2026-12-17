export {};
declare global {
  namespace Nitold {
    type PluginType = "metadata" | "tagger" | "hook" | "script" | "login";
    type Format = "zip" | "rar" | "seven_zip" | "tar" | "pdf" | "folder";

    interface Label {
      namespace: string; // "" for un-namespaced label
      value: string;
    }

    interface MetadataPatch {
      title?: string;
      description?: string | null;
      sourceUrl?: string | null;
      coverPageNo?: number | null; // 1-based; null clears custom cover
      addLabels?: Label[];
      removeLabels?: Label[];
    }

    interface InvocationContext<C = Record<string, unknown>> {
      readonly invocationId: string;
      readonly type: PluginType;
      readonly dryRun: boolean;
      /** Archive runs only. A login is linked; the broker still checks both grants. */
      readonly loginLinked?: boolean;
      readonly config: Readonly<C>;
      readonly input: Readonly<Record<string, unknown>>;
    }

    interface ArchiveMeta {
      readonly id: string;
      readonly revisionId: string;
      readonly displayName: string; // basename only, never host path
      readonly format: Format;
      readonly title: string;
      readonly description: string;
      readonly sourceUrl: string | null;
      readonly labels: readonly Label[];
      readonly pageCount: number;
    }

    interface CoverThumb {
      readonly mime: "image/jpeg" | "image/webp";
      readonly width: number;
      readonly height: number;
      readonly bytes: Uint8Array; // <= 256 KiB, safe for reverse image search upload
    }

    interface MultipartPart {
      name: string;
      value: string | Uint8Array;
      filename?: string;
      contentType?: string;
    }

    interface FetchOptions {
      method?: "GET" | "HEAD" | "POST";
      headers?: Record<string, string>;
      body?: string | Uint8Array;
      multipart?: MultipartPart[]; // for reverse image search / form upload
      timeoutMs?: number;
      maxBytes?: number;
      credentials?: "omit" | "plugin-bound";
      signal?: AbortSignal;
    }

    interface HttpResponse {
      readonly status: number;
      readonly ok: boolean;
      readonly url: string;
      readonly headers: Readonly<Record<string, string>>;
      text(): Promise<string>;
      json<T = unknown>(): Promise<T>;
      bytes(): Promise<Uint8Array>;
    }

    interface HtmlNode {
      text(): string;
      attr(name: string): string | null;
      first(selector: string): HtmlNode | undefined;
      select(selector: string): readonly HtmlNode[];
    }

    interface HtmlDocument {
      first(selector: string): HtmlNode | undefined;
      select(selector: string): readonly HtmlNode[];
    }

    interface Logger {
      info(message: string, fields?: Record<string, string | number | boolean | null>): void;
      warn(message: string, fields?: Record<string, string | number | boolean | null>): void;
      error(message: string, fields?: Record<string, string | number | boolean | null>): void;
    }

    interface SDK {
      readonly http: { fetch(url: string, options?: FetchOptions): Promise<HttpResponse> };
      readonly html: { parse(html: string): HtmlDocument };
      readonly archive: {
        getMeta(): Promise<ArchiveMeta>;
        /** SHA-1 of the selected cover file before rendering. Requires coverSha1. */
        readCoverSha1(): Promise<string>;
        readCoverThumb(options?: { maxWidth?: number; maxBytes?: number }): Promise<CoverThumb>;
        readImageHash(pageNo?: number): Promise<{ algorithm: "phash64-v1"; value: string }>;
      };
      readonly log: Logger;
    }

    interface LoginResult { ok: boolean; message?: string }
    type LoginHandler<C = Record<string, unknown>> =
      (ctx: InvocationContext<C>) => LoginResult | Promise<LoginResult>;

    type MetadataHandler<C = Record<string, unknown>> =
      (ctx: InvocationContext<C>) => MetadataPatch | Promise<MetadataPatch>;
  }
  const nitold: Nitold.SDK;
}
