// Package runlog records one line per cicada command in a local run log and
// reads it back.
//
// A command calls Begin first and Finish when it ends. Finish picks a store
// (the project's .cicada/telemetry folder, or the user state folder), builds
// one cicada.run.v1 line and appends it. Writing never fails the command:
// every error is dropped, and Finish waits at most 50 ms for the append.
//
// The reader half (Read, Runs, Show, Session, Trend, StoreInfo, Prune and the
// Render functions) backs the "cicada log" command. It only reads, apart from
// Prune, SetOff and the append in Finish.
//
// Nothing here opens a listener or sends data off the machine. A line holds
// no score text, no intents, no environment variables, no host name and no
// user name.
package runlog
