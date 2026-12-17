// The few members of Node these files use. A project normally has @types/node
// instead. Here the application is compiled with no host types, to show that
// the package and the modules it generates need none.

declare module "node:http" {
  export interface IncomingMessage extends AsyncIterable<Uint8Array> {
    readonly method?: string;
    readonly url?: string;
    readonly headers: Readonly<Record<string, string | string[] | undefined>>;
    readonly rawHeaders: readonly string[];
    readonly complete: boolean;
  }
  export interface ServerResponse {
    readonly headersSent: boolean;
    statusCode: number;
    writeContinue(): void;
    flushHeaders(): void;
    writeHead(status: number, headers: Readonly<Record<string, string>>): this;
    end(body: string): void;
  }
  type Listener = (request: IncomingMessage, response: ServerResponse) => void;
  export interface Server {
    on(event: "checkContinue", listener: Listener): this;
    on(event: "close", listener: () => void): this;
    on(event: "error", listener: (error: unknown) => void): this;
    listen(port: number, host?: string, listening?: () => void): this;
    address(): { readonly port: number } | string | null;
    close(): this;
  }
  export function createServer(listener: Listener): Server;
}

declare module "node:stream/consumers" {
  export function buffer(stream: AsyncIterable<Uint8Array>): Promise<Uint8Array>;
}

declare const process: {
  readonly env: { readonly PORT?: string };
  once(signal: "SIGTERM", listener: () => void): void;
};
