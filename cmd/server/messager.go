package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"

	"github.com/bogdan0570/status-dashboard/internal/store"
)

const webHook = "https://discord.com/api/webhooks/1581678296717066340/WjcAfdrAb2BySZUVKpvaeB8KJbBC2xR_qBuvAFWLsw5pT_N2H4j7Yd3Rvkew-kIyCMYR"

type Payload struct {
	Content string `json:"content,omitempty"`
}

func SendMessage(message string, history []store.Entry, isDown bool) bool {

	if !checkIfSent(history, isDown) {
		return false
	}

	body, err := json.Marshal(Payload{Content: message})
	if err != nil {
		log.Fatal(err)
		return false
	}

	resp, err := http.Post(webHook, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Fatal(err)
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		log.Println("Message sent succesfully")
		return true
	} else {
		log.Printf("Failed : %s", resp.Status)
		return false
	}
}

func checkIfSent(history []store.Entry, isDown bool) bool {
	any := false
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.MessageSent {
			any = true
		}
		if isDown && (entry.Up && entry.MessageSent) {
			return true //Mesaj ca e bine a fost trimis deci se poate de trimis mesaj ca a picat
		}
		if !isDown && (!entry.Up && entry.MessageSent) {
			return true //Mesaj ca e picat a fost trimis deci se poate de trimis mesaj ca acum e bine
		}
	}
	return !any
}
