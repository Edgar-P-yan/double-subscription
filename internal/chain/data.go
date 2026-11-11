package chain

import (
	_ "embed"
	"encoding/json"
)

//go:embed youtube-domains.json
var youtubeJSON []byte

//go:embed telegram-routing.json
var telegramJSON []byte

var youtubeDomains []string
var telegram struct {
	Domains []string `json:"domains"`
	IPs     []string `json:"ips"`
}

func init() {
	if json.Unmarshal(youtubeJSON, &youtubeDomains) != nil || len(youtubeDomains) == 0 {
		panic("invalid bundled YouTube data")
	}
	if json.Unmarshal(telegramJSON, &telegram) != nil || len(telegram.Domains) == 0 || len(telegram.IPs) == 0 {
		panic("invalid bundled Telegram data")
	}
}
