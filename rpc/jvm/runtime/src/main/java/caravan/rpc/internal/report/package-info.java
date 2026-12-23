/**
 * What the SDK tells whoever runs the process, off the paths that have work to do: {@link
 * caravan.rpc.internal.report.ReportQueue} runs reports one after another on a thread of its own, and
 * {@link caravan.rpc.internal.report.StandardError} is the process's one queue of text for standard
 * error. Nothing here knows of servers, calls or the stop.
 */
package caravan.rpc.internal.report;
