package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type telegramRelay struct {
	endpoint, secret string
}

var relayPath = regexp.MustCompile(`^/macros/s/[A-Za-z0-9_-]{16,200}/exec$`)
var relaySecret = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)

func configuredRelay() (telegramRelay, error) {
	settings := telegramRelay{endpoint: os.Getenv("AOE4_TELEGRAM_RELAY_URL"), secret: os.Getenv("AOE4_TELEGRAM_RELAY_SECRET")}
	if settings.endpoint == "" && settings.secret == "" {
		return settings, nil
	}
	u, err := url.Parse(settings.endpoint)
	if err != nil || u.Scheme != "https" || u.Host != "script.google.com" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || !relayPath.MatchString(u.Path) || !relaySecret.MatchString(settings.secret) {
		return settings, errors.New("Telegram relay configuration needs an Apps Script /exec URL and signing secret")
	}
	return settings, nil
}

type relayEnvelope struct {
	Version   int    `json:"v"`
	Time      int64  `json:"time"`
	Nonce     string `json:"nonce"`
	Action    string `json:"action"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

func signedRelayRequest(secret, action string, payload any, now time.Time) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	e := relayEnvelope{Version: 1, Time: now.Unix(), Nonce: newToken(16), Action: action, Payload: base64.RawURLEncoding.EncodeToString(raw)}
	signed := strings.Join([]string{"1", strconv.FormatInt(e.Time, 10), e.Nonce, e.Action, e.Payload}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signed))
	e.Signature = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return json.Marshal(e)
}

type relayReply struct {
	OK                bool   `json:"ok"`
	Code              string `json:"code"`
	PollID            string `json:"pollID"`
	TelegramReachable bool   `json:"telegramReachable"`
}

var relayClient = &http.Client{
	Timeout: 11 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// Apps Script serves ContentService responses through a one-time GET URL.
		if len(via) == 1 && req.Method == http.MethodGet && req.URL.Scheme == "https" &&
			req.URL.Host == "script.googleusercontent.com" && req.URL.User == nil &&
			req.URL.Path == "/macros/echo" {
			return nil
		}
		return http.ErrUseLastResponse
	},
}

func (relay telegramRelay) call(ctx context.Context, client *http.Client, action string, payload any) (relayReply, error) {
	var reply relayReply
	body, err := signedRelayRequest(relay.secret, action, payload, time.Now())
	if err != nil {
		return reply, errors.New("could not prepare the Telegram relay request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, relay.endpoint, bytes.NewReader(body))
	if err != nil {
		return reply, errors.New("could not prepare the Telegram relay request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return reply, errors.New("Telegram relay did not respond. Check the channel before retrying a send.")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&reply) != nil {
		return reply, errors.New("Telegram relay returned an unexpected response")
	}
	if !reply.OK {
		switch reply.Code {
		case "unauthorized":
			return reply, errors.New("Telegram relay rejected the signing secret or timestamp")
		case "bot_not_configured":
			return reply, errors.New("Telegram bot token has not been set in Apps Script")
		case "chat_not_configured":
			return reply, errors.New("Telegram destination chat has not been set in Apps Script")
		case "telegram_rejected":
			return reply, errors.New("Telegram rejected the relay request")
		case "telegram_unavailable", "telegram_unreachable":
			return reply, errors.New("Google Apps Script could not reach Telegram")
		default:
			return reply, errors.New("Telegram relay did not confirm the request")
		}
	}
	return reply, nil
}

func (relay telegramRelay) sendPoll(ctx context.Context, poll botPoll) (string, error) {
	payload := struct {
		Question string          `json:"question"`
		Options  []botPollOption `json:"options"`
	}{poll.Question, poll.Options}
	result, err := relay.call(ctx, relayClient, "sendPoll", payload)
	if err != nil {
		return "", err
	}
	if result.PollID == "" {
		return "", errors.New("Telegram relay did not return a poll ID")
	}
	return result.PollID, nil
}

func checkTelegramRelay(checkBot bool) error {
	relay, err := configuredRelay()
	if err != nil {
		return err
	}
	if relay.endpoint == "" {
		return errors.New("Telegram relay has not been configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	action := "probe"
	if checkBot {
		action = "getMe"
	}
	state, err := relay.call(ctx, relayClient, action, struct{}{})
	if err != nil {
		return err
	}
	if !checkBot && !state.TelegramReachable {
		return errors.New("Apps Script reached the relay but Telegram did not respond as expected")
	}
	fmt.Println("Telegram relay check passed.")
	return nil
}
