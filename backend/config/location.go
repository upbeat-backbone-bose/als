package config

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

func updateLocation() {
	log.Default().Println("Updating server location from internet...")

	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://ipapi.co/json/", http.NoBody)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		log.Default().Printf("parse location failed: %v", err)
		return
	}
	if _, ok := data["country_name"]; !ok {
		return
	}

	if _, ok := data["city"]; !ok {
		return
	}

	location := fmt.Sprintf("%s, %s", data["city"], data["country_name"])
	Config.SetRuntimeLocation(location)
	log.Default().Println("Server location: " + location)
	log.Default().Println("Updating server location from internet successed, from ipapi.co")
}
