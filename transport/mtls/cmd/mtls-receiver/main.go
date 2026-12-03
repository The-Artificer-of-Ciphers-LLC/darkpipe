// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"flag"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/darkpipe/darkpipe/transport/mtls/server"
)

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// handleConn proxies an accepted mTLS connection to the local home mail server.
func handleConn(conn net.Conn, targetAddr string) {
	defer conn.Close()

	target, err := net.DialTimeout("tcp", targetAddr, 10*time.Second)
	if err != nil {
		log.Printf("mtls-receiver: dial target %s: %v", targetAddr, err)
		return
	}
	defer target.Close()

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		_, _ = io.Copy(target, conn)
		if tc, ok := target.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()

	go func() {
		defer wg.Done()
		_, _ = io.Copy(conn, target)
		if closeWriter, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = closeWriter.CloseWrite()
		}
	}()

	wg.Wait()
}

func main() {
	listenAddr := flag.String("listen", envOrDefault("MTLS_LISTEN_ADDR", ":8443"), "mTLS listen address")
	targetAddr := flag.String("target", envOrDefault("MTLS_TARGET_ADDR", "127.0.0.1:25"), "home mail server target address")
	caCert := flag.String("ca", envOrDefault("MTLS_CA_CERT", "/etc/darkpipe/mtls/ca.crt"), "path to CA certificate PEM")
	serverCert := flag.String("cert", envOrDefault("MTLS_SERVER_CERT", "/etc/darkpipe/mtls/server.crt"), "path to server certificate PEM")
	serverKey := flag.String("key", envOrDefault("MTLS_SERVER_KEY", "/etc/darkpipe/mtls/server.key"), "path to server private key PEM")
	flag.Parse()

	srv, err := server.NewServer(*listenAddr, *caCert, *serverCert, *serverKey)
	if err != nil {
		log.Fatalf("mtls-receiver: init server: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("mtls-receiver: shutting down")
		_ = srv.Close()
	}()

	log.Printf("mtls-receiver: listening on %s -> %s", *listenAddr, *targetAddr)
	if err := srv.Serve(func(conn net.Conn) {
		handleConn(conn, *targetAddr)
	}); err != nil {
		log.Fatalf("mtls-receiver: serve: %v", err)
	}
}
