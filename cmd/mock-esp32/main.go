// Command mock-esp32 stands in for the real ESP32 sensor so the whole demo
// runs without hardware. It answers request/reply on the LOCAL NATS subject
// the bridge reads, returning a chip temperature as a bare float string
// (e.g. "47.5") — exactly what the real ESP32 sends.
//
// The value starts at MOCK_TEMP (default 45.0 °C) and, if MOCK_RISE_C_PER_S is
// set, climbs over time — handy for demoing the agent's verdict flipping from
// "fine" to "too hot" without a heat gun.
package main

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/nats-io/nats.go"
)

const espSubject = "ionode-01.hal.chip_temp"

func main() {
	url := getenv("NATS_LOCAL_URL", "nats://127.0.0.1:4222")
	nc, err := nats.Connect(url, nats.Name("mock-esp32"))
	if err != nil {
		log.Fatalf("connect (%s): %v", url, err)
	}
	defer nc.Close()

	base := envFloat("MOCK_TEMP", 45.0)
	rise := envFloat("MOCK_RISE_C_PER_S", 0.0)
	start := time.Now()

	_, err = nc.Subscribe(espSubject, func(m *nats.Msg) {
		t := base + rise*time.Since(start).Seconds()
		_ = m.Respond([]byte(fmt.Sprintf("%.1f", t)))
	})
	if err != nil {
		log.Fatalf("subscribe: %v", err)
	}

	log.Printf("mock-esp32 answering %q on %s", espSubject, url)
	log.Printf("  base %.1f°C, rise %.2f°C/s", base, rise)
	log.Printf("press Ctrl+C to stop")
	select {} // block forever
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v := os.Getenv(k); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}
