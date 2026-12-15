package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/bogdan0570/status-dashboard/internal/alerts"
)

type Messager struct {
	events  chan alerts.Event
	client  *http.Client
	webhook string
}

func NewMessager(url string) *Messager {
	return &Messager{events: make(chan alerts.Event, 100), client: &http.Client{Timeout: 5 * time.Second}, webhook: url}
}

func (m *Messager) Notify(ev alerts.Event) {
	select {
	case m.events <- ev:
	default:
		log.Printf("Chain-ul de notificari este plin, pentru %s nu va fi trimis nici o notificare", ev.Target)
	}
}

func (m *Messager) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-m.events:
			if err := m.send(ctx, ev); err != nil {
				log.Printf("Eroare la trimitere notificare pentru %s: %v", ev.Target, err)
			}
		}
	}
}

type Payload struct {
	Content string `json:"content,omitempty"`
}

func (m *Messager) send(ctx context.Context, ev alerts.Event) error {
	mesaj := ""
	switch ev.Kind {
	case alerts.Down:
		mesaj = fmt.Sprintf("🔴 **%s** a picat la %s.\nMesaj eroare: %s",
			ev.Target, ev.DownSince.Format("15:04:05"), ev.Err)
	case alerts.Recovered:
		mesaj = fmt.Sprintf("🟢 **%s** si-a revenit la %s.\nA fost picat %s (de la %s).",
			ev.Target, ev.At.Format("15:04:05"),
			ev.At.Sub(ev.DownSince).Round(time.Second), ev.DownSince.Format("15:04:05"))
	case alerts.Slow:
		mesaj = fmt.Sprintf("🟠 **%s** raspunde greu de la %s.\nLatenta: %s (limita: %s)",
			ev.Target, ev.SlowSince.Format("15:04:05"),
			ev.Latency.Round(time.Millisecond), ev.MaxLatency)
	case alerts.LatencyOK:
		mesaj = fmt.Sprintf("🟢 **%s** are din nou latenta buna la %s.\nLatenta: %s (limita: %s), a fost lent %s.",
			ev.Target, ev.At.Format("15:04:05"),
			ev.Latency.Round(time.Millisecond), ev.MaxLatency,
			ev.At.Sub(ev.SlowSince).Round(time.Second))
	}
	body, err := json.Marshal(Payload{Content: mesaj})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.webhook, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		log.Println("Message sent succesfully")
		return nil
	} else {
		log.Printf("Failed : %s", resp.Status)
		return fmt.Errorf("discord a raspuns %s", resp.Status)
	}
}
