// The JSON lines a server or fixture writes on standard output, one object per
// line (conformance/startup-driver.md). Pipes are written synchronously, so a
// line is out before the next statement runs.

export function emit(event: string, fields: Readonly<Record<string, unknown>> = {}): void {
  process.stdout.write(`${JSON.stringify({ event, ...fields })}\n`);
}

/** The SDK's before-ready hook body: once the socket is bound, say where. */
export function announceListening(handle: { readonly address: string; readonly port: number }): void {
  emit("listening", { address: handle.address, port: handle.port });
}
