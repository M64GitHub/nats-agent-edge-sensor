// Command bridge is a NATS microservice that bridges two NATS systems.
//
// It serves a request/reply endpoint on a CLOUD NATS (NGS / "synadia-cloud")
// so a cloud-side agent can call it as a tool. On each call it reaches DOWN to
// a LOCAL NATS (127.0.0.1) to read an ESP32's chip-temperature sensor, then
// replies to the cloud caller with the reading.
//
//	cloud agent ──tool──▶  [cloud: sensors.chip_temp]  ──▶ bridge
//	                                                         │
//	                       [local: ionode-01.hal.chip_temp] ◀── ESP32
//
// The two connections are the whole point: the agent never knows the sensor
// lives on a different NATS domain — it just calls a subject.
//
// Cloud connection: a `nats` CLI context (NATS_CONTEXT, default
// "synadia-cloud"), or NATS_URL + optional NATS_CREDS.
// Local connection: NATS_LOCAL_URL (default nats://127.0.0.1:4222), no auth.
package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/micro"
)

const (
	cloudSubject = "sensors.chip_temp"       // what the agent's tool calls (cloud)
	espSubject   = "ionode-01.hal.chip_temp" // what the ESP32 answers on (local)
)

func main() {
	// CLOUD connection — reachable by the agent.
	cloud, err := connectCloud()
	if err != nil {
		log.Fatalf("cloud connect: %v", err)
	}
	defer cloud.Close()

	// LOCAL connection — where the ESP32 lives.
	localURL := getenv("NATS_LOCAL_URL", "nats://127.0.0.1:4222")
	local, err := nats.Connect(localURL, nats.Name("sensor-bridge (local)"))
	if err != nil {
		log.Fatalf("local connect (%s): %v", localURL, err)
	}
	defer local.Close()

	// Register the microservice on the CLOUD so it shows up in `nats micro ls`.
	svc, err := micro.AddService(cloud, micro.Config{
		Name:        "sensor-bridge",
		Version:     "0.1.0",
		Description: "Bridges a cloud agent to an ESP32 chip-temp sensor on localhost",
	})
	if err != nil {
		log.Fatalf("add service: %v", err)
	}

	err = svc.AddEndpoint("chip_temp",
		micro.HandlerFunc(func(req micro.Request) {
			// Reach down to the ESP32 on the LOCAL NATS, pass the reading up.
			msg, err := local.Request(espSubject, nil, 2*time.Second)
			if err != nil {
				log.Printf("local read failed: %v", err)
				_ = req.Error("503", "sensor unavailable", nil)
				return
			}
			log.Printf("chip_temp -> %s", msg.Data)
			_ = req.Respond(msg.Data)
		}),
		micro.WithEndpointSubject(cloudSubject),
	)
	if err != nil {
		log.Fatalf("add endpoint: %v", err)
	}

	log.Printf("sensor-bridge up")
	log.Printf("  cloud endpoint : %s  (serving the agent)", cloudSubject)
	log.Printf("  local sensor   : %s  (reading the ESP32 at %s)", espSubject, localURL)
	log.Printf("press Ctrl+C to stop")
	select {} // block forever
}

// connectCloud connects to the cloud NATS using a `nats` CLI context
// (NATS_CONTEXT, default "synadia-cloud"), falling back to NATS_URL +
// optional NATS_CREDS when NATS_URL is set.
func connectCloud() (*nats.Conn, error) {
	const name = "sensor-bridge (cloud)"
	if os.Getenv("NATS_URL") != "" {
		opts := []nats.Option{nats.Name(name)}
		if creds := os.Getenv("NATS_CREDS"); creds != "" {
			opts = append(opts, nats.UserCredentials(creds))
		}
		return nats.Connect(os.Getenv("NATS_URL"), opts...)
	}
	ctx := getenv("NATS_CONTEXT", "synadia-cloud")
	url, creds, err := readContext(ctx)
	if err != nil {
		return nil, err
	}
	opts := []nats.Option{nats.Name(name)}
	if creds != "" {
		opts = append(opts, nats.UserCredentials(creds))
	}
	return nats.Connect(url, opts...)
}

// readContext reads ~/.config/nats/context/<name>.json and returns its url and
// creds path — the same context files the `nats` CLI and the TS agent use.
func readContext(name string) (url, creds string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(home, ".config", "nats", "context", name+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	var ctx struct {
		URL   string `json:"url"`
		Creds string `json:"creds"`
	}
	if err := json.Unmarshal(data, &ctx); err != nil {
		return "", "", err
	}
	if ctx.URL == "" {
		ctx.URL = nats.DefaultURL
	}
	return ctx.URL, ctx.Creds, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
