package main

import (
	"io/fs"
	"strings"
)

type draftBudget struct {
	Name  string
	Coins int
}

var draftBudgets = []draftBudget{{"Seed A", 10}, {"Seed B", 15}, {"Seed C", 20}, {"Custom", 0}}

func draftBudgetFor(options []draftBudget, seed string) int {
	for _, option := range options {
		if option.Name == seed {
			return option.Coins
		}
	}
	return 0
}

func civilizationFlag(name string) string {
	name = strings.ToLower(strings.NewReplacer("'", "", "’", "", "-", " ").Replace(name))
	slug := strings.Join(strings.Fields(name), "_")
	if slug != "" && strings.IndexFunc(slug, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r == '_')
	}) == -1 {
		path := "static/flags/" + slug + ".webp"
		if _, err := fs.Stat(assets, path); err == nil {
			return "/" + path
		}
	}
	return artworkURL("static/flags/unknown.webp", "/static/icons/shield.png")
}

func mapImage(name string) string {
	slug := strings.Join(strings.Fields(strings.ToLower(strings.NewReplacer("'", "", "’", "").Replace(name))), "-")
	switch slug {
	case "black-forest":
		slug = "blackforest"
	case "lake-side":
		slug = "lakeside"
	case "high-view":
		slug = "highview"
	case "shamble-hill":
		slug = "shamble-hills"
	case "egc-golden-stream":
		slug = "golden-stream"
	}
	if slug == "" || strings.Trim(slug, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return ""
	}
	return artworkURL("static/maps/"+slug+".webp", "")
}

func coinFace(back bool) string {
	front := artworkURL("static/madok-coin.webp", "/static/icons/trophy.png")
	if back {
		return artworkURL("static/madok-coin-back.webp", front)
	}
	return front
}

func artworkURL(path, fallback string) string {
	if _, err := fs.Stat(assets, path); err == nil {
		return "/" + path
	}
	return fallback
}

func metricIcon(label string) string {
	switch label {
	case "Community members", "Player records":
		return "users"
	case "Recorded matches", "Results to review":
		return "swords"
	case "Tournament archives":
		return "archive"
	case "Pending registrations":
		return "clipboard-check"
	default:
		return "trophy"
	}
}
