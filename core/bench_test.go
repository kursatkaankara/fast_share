package core

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/kursatkaankara/fast_share/dht"
)

type discardSink struct{}
type discardWriter struct{}

func (discardSink) Create(IncomingFile) (FileWriter, error) { return discardWriter{}, nil }
func (discardWriter) Write(p []byte) (int, error)           { return len(p), nil }
func (discardWriter) Commit() (string, error)               { return "", nil }
func (discardWriter) Abort()                                {}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { return len(p), nil }

// TestThroughput measures loopback throughput; run with FASTSHARE_BENCH=1.
func TestThroughput(t *testing.T) {
	if os.Getenv("FASTSHARE_BENCH") == "" {
		t.Skip("set FASTSHARE_BENCH=1")
	}
	for _, mode := range []string{"lan-tcp", "quic"} {
		fake, _ := dht.NewFakeNetwork(10)
		portA, portB := freeUDPPort(t), freeUDPPort(t)
		mk := func(name string, my, other int) *testPeer {
			return newTestPeer(t, name, func(o *Options) {
				o.Sink = discardSink{}
				o.Logf = nil
				if mode == "quic" {
					o.DisableLAN, o.Internet, o.DHTBootstrap = true, true, fake.Bootstrap()
				} else {
					o.LANPort, o.LANTargets = my, []string{fmt.Sprintf("127.0.0.1:%d", other)}
				}
			})
		}
		a, b := mk("A", portA, portB), mk("B", portB, portA)
		code, _ := a.n.GenerateCode()
		_ = b.n.Join(code)
		b.waitFor(t, "connected", 20*time.Second, isConnected)
		a.waitFor(t, "connected", 20*time.Second, isConnected)
		const size = 1 << 30
		start := time.Now()
		if err := a.n.SendFile(context.Background(), "x", "", size, io.LimitReader(zeroReader{}, size)); err != nil {
			t.Fatal(err)
		}
		el := time.Since(start)
		t.Logf("%s: %.0f MB/s", mode, float64(size)/el.Seconds()/1e6)
		a.n.Close()
		b.n.Close()
		fake.Close()
	}
}
