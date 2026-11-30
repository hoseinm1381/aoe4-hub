package main

import (
	"encoding/json"
	"net/http"
	"net/url"
)

var persian = func() map[string]string {
	data, _ := assets.ReadFile("static/fa.json")
	var messages map[string]string
	if err := json.Unmarshal(data, &messages); err != nil {
		panic("invalid Persian translation catalog")
	}
	return messages
}()

func translate(lang, text string) string {
	if lang == "fa" {
		if localized := persian[text]; localized != "" {
			return localized
		}
	}
	return text
}

func locale(r *http.Request) string {
	if language := r.URL.Query().Get("lang"); language == "fa" || language == "en" {
		return language
	}
	if cookie, err := r.Cookie("aoe4_language"); err == nil && cookie.Value == "fa" {
		return "fa"
	}
	return "en"
}

func localeLink(r *http.Request, prefix, target string) string {
	query := r.URL.Query()
	query.Set("lang", target)
	query.Del("message")
	path := url.URL{Path: prefix + r.URL.Path, RawQuery: query.Encode()}
	return path.String()
}
