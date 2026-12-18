//go:build ignore

// Local integration fixture only. Do not point production gateways at it.
// Run with go run ./scripts/content-risk-miniredis.go -port 16379
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func main() {
	port := flag.Int("port", 16379, "loopback Redis fixture port")
	freeze := flag.Bool("freeze", false, "hold TIME and expiry fixed at startup")
	flag.Parse()
	server := miniredis.NewMiniRedis()
	if *freeze {
		server.SetTime(time.Now())
	}
	if err := server.StartAddr(fmt.Sprintf("127.0.0.1:%d", *port)); err != nil {
		log.Fatal(err)
	}
	defer server.Close()
	log.Printf("isolated miniredis on %s (freeze=%t)", server.Addr(), *freeze)
	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)
	// Miniredis does not age TTLs automatically.
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case <-done:
			return
		case now := <-tick.C:
			if !*freeze {
				server.FastForward(now.Sub(last))
				last = now
			}
		}
	}
}
