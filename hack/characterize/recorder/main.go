// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command recorder saves every request it receives, byte for byte, with a
// description beside it, and answers 200. The first segment of the path
// names the engine that sent it: /flink/api/v1/lineage is Flink's.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("addr", ":5000", "address to listen on")
	dir := flag.String("dir", "/recordings", "directory to save requests in; must be empty")
	flag.Parse()
	r, err := newRecorder(*dir, time.Now)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: *addr, Handler: handler(r), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("recorder: saving into %s, listening on %s", *dir, *addr)
	log.Fatal(srv.ListenAndServe())
}
