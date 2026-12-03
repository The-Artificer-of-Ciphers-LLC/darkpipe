// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/darkpipe/darkpipe/transport/mtls/client"
	"github.com/darkpipe/darkpipe/transport/mtls/server"
	"github.com/darkpipe/darkpipe/transport/mtls/testutil"
)

func TestHandleConn_ProxiesBidirectionally(t *testing.T) {
	t.Parallel()

	// Start a mock home SMTP/echo target
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	defer targetLn.Close()

	go func() {
		for {
			c, err := targetLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = conn.Write([]byte("220 home.local ESMTP\r\n"))
				buf := make([]byte, 64)
				n, _ := conn.Read(buf)
				if n > 0 {
					_, _ = conn.Write(buf[:n])
				}
			}(c)
		}
	}()

	certs := testutil.GenerateCertFiles(t, t.TempDir())
	srv, err := server.NewServer("127.0.0.1:0", certs.CACert, certs.ServerCert, certs.ServerKey)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	ln, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleConn(conn, targetLn.Addr().String())
		}
	}()

	cli, err := client.NewClient(ln.Addr().String(), certs.CACert, certs.ClientCert, certs.ClientKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	conn, err := cli.Connect(t.Context())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	if _, err := conn.Write([]byte("QUIT\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := "220 home.local ESMTP\r\nQUIT\r\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", string(got), want)
	}
}
