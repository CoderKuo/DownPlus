// The module loader accepts only @downplus/sdk. No browser or Node environment is required.
export type Awaitable<T> = T | Promise<T>
export type PluginKind = 'resolver' | 'processor' | 'subscription' | 'notification' | 'storage' | 'automation' | 'theme'
export interface Manifest {
  id: string
  name: string
  description?: string
  author?: string
  version: `${number}.${number}.${number}`
  apiVersion: 1
  type: PluginKind
  entry: `${string}.js` | `${string}.ts`
  /** Resolver only. Exact HTTPS origin and path, with optional trailing wildcard. */
  matches?: string[]
  permissions: {
    /** Exact lowercase public hostnames, not wildcards or URLs. */
    network?: string[]
    storage?: boolean
    settings?: boolean
    refresh?: boolean
    task?: boolean
    ui?: boolean
  }
}
export interface Format {
  url: string
  quality: string
  extension: string
  /** Bytes; zero means unknown. */
  size: number
}
export interface Resolution {
  title: string
  type?: string
  cover?: string
  author?: string
  formats: Format[]
}
export interface PluginURL {
  readonly href: string
  readonly protocol: string
  readonly host: string
  readonly hostname: string
  readonly pathname: string
  readonly origin: string
  readonly search: string
  readonly searchParams: {
    has(key: string): boolean
    get(key: string): string | null
    getAll(key: string): string[]
  }
  toString(): string
}
export interface FileInfo { name: string; size: number }
export interface Action { name: string; category?: string }
export interface Event { kind: string; title?: string; source?: string; file?: FileInfo }
export type MediaKind = 'video' | 'audio' | 'image' | 'document' | 'archive' | 'other'
export interface Context {
  /** GET only. Every hop must use HTTPS and an approved exact hostname. No session credentials. */
  readonly http: {
    getText(url: string): Promise<string>
    getJSON<T = unknown>(url: string): Promise<T>
  }
  readonly html: { text(html: string): string; links(html: string): string[] }
  readonly xml: { values(xml: string, localName: string): string[] }
  readonly storage: { get(key: string): string | null; set(key: string, value: string): void; delete(key: string): void }
  readonly log: { info(code: string): void; warn(code: string): void }
  readonly media: { inspect(name: string): { extension: string; kind: MediaKind } }
  /** Host-reviewed task suggestions only; this does not access the download engine. */
  readonly task: { submit(format: Format): void }
  readonly settings: { get(key: string): string | null }
  readonly i18n: { locale: string; t(key: string): string }
  /** Plain text only, never evaluated in the UI. */
  readonly ui: { message(text: string): void }
}
export interface Plugin {
  resolve?(ctx: Context, url: PluginURL): Awaitable<Resolution>
  refresh?(ctx: Context, url: PluginURL): Awaitable<Resolution>
  process?(ctx: Context, file: FileInfo): Awaitable<Action>
  subscription?(ctx: Context, event: Event): Awaitable<void>
  notification?(ctx: Context, event: Event): Awaitable<void>
  automation?(ctx: Context, event: Event): Awaitable<void>
  /** An adapter may return a proposed authorized resource, never a path or credentials. */
  storage?(ctx: Context, event: Event): Awaitable<void>
  theme?(ctx: Context, event: Event): Awaitable<{ colors: Record<string, string> }>
}
export function definePlugin(plugin: Plugin): Plugin { return plugin }

declare global {
  const URL: { new (url: string, base?: string): PluginURL }
  function fetch(url: string): Promise<{ readonly ok: true; text(): Promise<string>; json<T = unknown>(): Promise<T> }>
  function setTimeout(callback: () => void, delay?: number): number
  function clearTimeout(handle: number): void
}
