# AoE4 Telegram relay

The relay sends outbound Bot API requests through Google Apps Script. The Go app signs each request with HMAC-SHA256 and a short-lived nonce. The relay permits only connectivity checks, bot identity checks, two-option polls and plain-text messages to one configured chat. The legacy script and existing Telegram webhook can keep running during setup.

## Set up a standalone relay

1. In Apps Script, create a **new standalone project** and paste [Code.gs](Code.gs) into it. Use [appsscript.json](appsscript.json) as the manifest.
2. In **Project Settings → Script properties**, add `AOE4_RELAY_SECRET` with a new random base64url secret of at least 43 characters. For live sends, add `AOE4_TELEGRAM_BOT_TOKEN` and `AOE4_TELEGRAM_CHAT_ID` for the intended bot and group. Keep these values in Script Properties.
3. Deploy as a web app with **Execute as me** and **Who has access: Anyone**, then copy its `https://script.google.com/macros/s/…/exec` URL. The public URL accepts only correctly signed requests.
4. Give the Go service `AOE4_TELEGRAM_RELAY_URL` and `AOE4_TELEGRAM_RELAY_SECRET` in its protected runtime environment. The relay secret must match the Apps Script property. Use the distinct `AOE4_TELEGRAM_WEBHOOK_SECRET` for incoming updates to Go.

Use `aoe4hub telegram-check` to check connectivity without sending anything to the group. Use `aoe4hub telegram-check -bot` to verify the bot identity endpoint once the token is configured. Switch incoming updates to the Go webhook only after the owner coordinates the cutover and both directions have passed testing. Telegram supports one webhook per bot.

## Local checks

Run `node --test ops/telegram-relay/relay.test.cjs` from the project root. These tests simulate Apps Script and Telegram and check signatures, request expiry, duplicate requests, and chat confinement.
