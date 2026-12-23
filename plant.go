package discordbot

import (
	"net/url"
	"strings"
)

// PlantedScheme is a planted CodeQL finding (go/incomplete-url-scheme-check).
func PlantedScheme(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || strings.HasPrefix(strings.ToLower(raw), "javascript:") || u.Scheme == "javascript" {
		return "about:blank"
	}
	return raw
}
