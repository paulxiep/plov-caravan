// The part of node:http that main.ts uses. The application is compiled with no
// host types, as the package's own declarations need none, so the few Node
// members it calls are declared here.

declare module "node:http" {
  interface IncomingMessage extends AsyncIterable<Uint8Array> {
    readonly method?: string;
    readonly url?: string;
    readonly headers: Readonly<Record<string, string | string[] | undefined>>;
  }
  interface ServerResponse {
    writeHead(status: number, headers: Readonly<Record<string, string>>): this;
    end(body: string): void;
  }
  interface Server {
    listen(port: number, host: string, listening: () => void): this;
    address(): { readonly port: number } | string | null;
    close(): this;
  }
  export function createServer(listener: (request: IncomingMessage, response: ServerResponse) => void): Server;
}
