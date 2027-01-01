// ©Hayabusa Cloud Co., Ltd. 2027. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"errors"
	"net"
	"testing"

	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/zh3"
)

func TestServerSetupFailure(t *testing.T) {
	occupied, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := uint16(occupied.LocalAddr().(*net.UDPAddr).Port)
	cfg, err := localTLS()
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), port, serverConfig(cfg), nil); !errors.Is(err, sock.ErrAddressInUse) {
		t.Fatalf("busy port: %v", err)
	}
}

func TestClientSetupFailure(t *testing.T) {
	cfg, err := localTLS()
	if err != nil {
		t.Fatal(err)
	}
	server := serverConfig(cfg)
	var opened int
	server.OnOpen = func(_ *zh3.Conn, err error) {
		opened++
		if err != urex.ErrClosed {
			t.Errorf("pending accept: %v", err)
		}
	}
	// Missing client TLS must unwind the admitted server before Run starts.
	if err := run(t.Context(), 0, server, &zh3.Config{}); err != zh3.ErrState {
		t.Fatalf("client setup: %v", err)
	}
	if opened != 1 {
		t.Fatalf("got %d opening results, want one", opened)
	}
}

func Example() {
	if err := runLoopback(); err != nil {
		panic(err)
	}
	// Output:
	// GET /ready 200 ready
	// WebTransport session established
}
