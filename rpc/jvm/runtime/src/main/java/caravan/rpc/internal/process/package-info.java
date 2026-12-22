/**
 * The stop of a process that serves standalone ({@code wire/startup-v2.md} §9), in three parts with
 * one owner each. {@link caravan.rpc.internal.process.ProcessStop} owns what is the process's: the
 * stop signals, whose handlers are {@link caravan.rpc.internal.process.StopSignals}, and the one
 * decision under the one lock, a stop or a server's failed start-up, whichever is first. {@link
 * caravan.rpc.internal.process.MainRun} is what is one run's: {@code main}'s thread and its
 * interruption, its stop callbacks, whether it is waited for and how it ended. {@link
 * caravan.rpc.internal.process.ServerHold} is one listener's part. {@code StopSequence} then does
 * what a stop does, in order and with no lock held. {@link caravan.rpc.internal.process.RunThread} says
 * whether a thread is inside a run.
 */
package caravan.rpc.internal.process;
