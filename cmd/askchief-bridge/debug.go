package main

import (
	"expvar"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
)

// serveDebug serves Go's profiles and runtime counters when
// ASKCHIEF_BRIDGE_DEBUG_ADDR names an address (the chaos and soak harness
// uses it to watch goroutines and memory). Off unless set; nothing here
// reaches a database or the relay.
func serveDebug(log *slog.Logger) {
	addr := os.Getenv("ASKCHIEF_BRIDGE_DEBUG_ADDR")
	if addr == "" {
		return
	}
	expvar.Publish("goroutines", expvar.Func(func() any { return runtime.NumGoroutine() }))
	mux := http.NewServeMux()
	mux.Handle("/debug/vars", expvar.Handler())
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	go func() {
		if err := http.ListenAndServe(addr, mux); err != nil {
			log.Warn("debug server stopped", "err", err)
		}
	}()
}
