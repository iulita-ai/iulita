package remoteaccess

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestConnectionDiagnostics(t *testing.T) {
	for _, test := range []struct {
		name, code, stage string
		hop               int
	}{
		{"authentication", "authentication_rejected", "handshake", 1},
		{"host_trust", "host_key_mismatch", "handshake", 1},
		{"second_hop_authentication", "authentication_rejected", "handshake", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			ep, _ := testSSHServer(t)
			endpoints := []TransportEndpoint{ep}
			if test.hop == 2 {
				target, _ := testSSHServer(t)
				endpoints = append(endpoints, target)
			}
			if test.name == "host_trust" {
				other, _ := testSSHServer(t)
				endpoints[0].HostKeys = other.HostKeys
			} else {
				endpoints[len(endpoints)-1].Password = "PRIVATE-SECRET-CANARY" // # gitleaks:allow -- deliberately invalid localhost test credential
			}
			result, err := (NativeTransport{}).Run(context.Background(), TransportRequest{Endpoints: endpoints, Command: "true", Timeout: time.Second * 5})
			if err == nil || result.Dispatched || result.ErrorCode != test.code || result.ErrorStage != test.stage || result.ErrorHop != test.hop {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if strings.Contains(err.Error(), "CANARY") || strings.Contains(err.Error(), ep.Address) {
				t.Fatal("connection diagnostic leaked private input")
			}
		})
	}
}

func TestConnectionLossIsNotAuthenticationRejection(t *testing.T) {
	ep, _ := testSSHServer(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, e := l.Accept()
		if e == nil {
			c.Close()
		}
	}()
	ep.Port = l.Addr().(*net.TCPAddr).Port
	_, _, err = ConnectNative(context.Background(), []TransportEndpoint{ep}, time.Second)
	var cause *ConnectionError
	if !errors.As(err, &cause) || cause.Code != "handshake_failed" {
		t.Fatalf("cause=%v", err)
	}
	var c *ConnectionError
	if err := connectionError(io.EOF, "handshake_failed", "handshake", 1); !errors.As(err, &c) || c.Code != "handshake_failed" {
		t.Fatal(err)
	}
}

func TestConnectionRefusedDiagnostic(t *testing.T) {
	ep, _ := testSSHServer(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ep.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	result, err := (NativeTransport{}).Run(context.Background(), TransportRequest{Endpoints: []TransportEndpoint{ep}, Command: "true", Timeout: time.Second})
	if err == nil || result.ErrorCode != "connection_refused" || result.ErrorStage != "connect" || result.Dispatched {
		t.Fatalf("%+v %v", result, err)
	}
}
