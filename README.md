# AoE4 Hub

Go web application for the AoE4 Persian community tournament site and its administration portal. Both hostnames use the same SQLite database and tournament rules. The server renders HTML and embeds its templates and static files in the executable.

## Local development

Install Go 1.27.4 or later, then run:

```sh
go test ./...
go run . serve -db aoe4.sqlite
```

The public site is at `http://127.0.0.1:8784/` and the admin portal is at `http://127.0.0.1:8784/admin/`. The unqualified local admin path is available only when dedicated hostnames are absent. Run `go run . account -db aoe4.sqlite -user owner -must-change` with an initial password on stdin to create an admin. Use the admin player page to issue player logins.

## Workbook import

Download the entire Google workbook in Excel format. The importer runs in one transaction against a fresh database. It preserves IDs, archived season status, historic Elo, tournament data, and a workbook row archive. It omits old PINs from the archive. It returns the same report if you retry the identical export.

```sh
go run . import -db aoe4.sqlite -workbook /private/aoe4-export.xlsx
```

The report includes legacy rows whose players could not be linked, unusual series formats, and matches marked active under archived tournaments. The raw workbook copy is private and must remain outside version control and the web root. Treat late legacy writes as a new export and reconcile them before opening the new site for production writes.

## Player access and registrations

The admin Registrations page can open a general sign-up window before a tournament exists. Choose the approved general sign-ups in tournament setup when building a roster. To tie sign-ups to a specific draft and use its approved roster automatically, open registration from that tournament. New applicants choose a password and can sign in once an admin approves them. Returning players sign in before submitting.

Admins can reopen the previous general window with its existing roster, restore the linked legacy roster into a general window, and export a filtered registration CSV. During tournament setup, select **Include the last approved general roster** to populate fixtures from those approvals. Archived tournaments and historical signup rows remain separate.

The public browser can save a draft locally or export a shareable image without an account. Approved players can submit official lineups while their signup window or tournament is open. The site keeps lineup history and ignores identical retries. **Catalogs → Civ Shop settings** controls the official A/B/C budgets and can pause official submissions. Both the browser and the server apply the current budget and five-pick limit.

To restore legacy player access, prepare salted verifiers from a current workbook on a trusted local machine. Feed the protected output to the server's import command through a secure channel. Keep the workbook and verifier file out of Git and remove the temporary verifier file after use.

```sh
umask 077
go run . prepare-legacy-access -workbook /private/aoe4-export.xlsx > /private/legacy-access.json
go run . restore-legacy-access -db aoe4.sqlite < /private/legacy-access.json
```

Restoration matches the player name and available AoE4 World ID. It skips players with existing accounts and reports any unmatched or blocked records. The old player name and PIN can be used to sign in once and set a new password. The PIN is never stored in the destination database in plaintext.

## Deployment

[aoe4hub.service.example](ops/aoe4hub.service.example) runs the application as an isolated service account on loopback. The SQLite database lives under `/var/lib/aoe4hub`. Build the Linux binary with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath`. Create the `aoe4hub` service account, put the binary at `/opt/aoe4hub/bin/aoe4hub`, and set `AOE4_PUBLIC_HOST` and `AOE4_ADMIN_HOST` in the protected runtime environment. Terminate HTTPS at your reverse proxy and forward both hostnames to the loopback listener.

`aoe4hub-backup.timer` runs a nightly online SQLite backup, checks integrity and foreign keys, and verifies a restore in memory. Backup files are root-only and retained for 14 days under `/var/backups/aoe4hub`.

Tournament admins can publish fixtures before starting a tournament, pin an event to the homepage, and set its Telegram or Discord invite link. Registration state controls the homepage signup action. Tournament details and statistics share an event selector. Player records use saved results with identifiable winners and show head-to-head, events and recorded civilization picks.

The BO1 match draft uses the Persian League 3 map pool. In the linked Budget Tournament, players go through four map bans and then independently lock one civilization from each of their approved lineups. A hidden pick reserves a copy; after both picks reveal, the result form uses the drafted map and civilizations automatically. The public `/draft` route offers solo and link-based practice rooms with the same map sequence and no official inventory.

To stage the legacy Budget Tournament, prepare a protected payload from a current workbook with `prepare-budget-league` and the explicit event and withdrawal flags. Run `stage-budget-league` on stdin for a rollback-only preview. Rerun with `-apply` to create the approved roster, lineups, missing accounts and single BO1 round robin in a single transaction. Admins publish or start the draft from Tournaments. Keep workbooks and staged payloads outside Git.

Admin prediction polls use the signed [Apps Script relay](ops/telegram-relay/README.md). Set the bot token and fixed chat ID in Apps Script Script Properties, and set the relay URL, signing secret and separate incoming webhook secret in the protected Go runtime environment. Run the signed connectivity and bot identity checks before coordinating a webhook cutover. Public prediction history shows each participant's choices after voting closes.

The `sync` command refreshes public ranked ratings from AoE4 World. Use `civ-sync -player <AoE4 World ID>` to refresh an individual player's civilization statistics.

## Artwork

The public checkout includes [Lucide](https://github.com/lucide-icons/lucide/tree/a05d1700c9aad259b076faa696107d303823bec5) icons with their [license](static/icons/LICENSE.txt), and civilization flags under `static/flags/`. Go embeds these files in the server binary. When adding a civilization, commit its WebP flag with the lowercase, underscore-separated civilization name. You can supply licensed coin artwork at `static/madok-coin.webp` and `static/madok-coin-back.webp` before building.

Persian typography uses [Vazirmatn 33.003](https://github.com/rastikerdar/vazirmatn/releases/tag/v33.003), with the [SIL Open Font License](static/fonts/OFL.txt) included.

The deployed community site displays the original Madok Coin from the legacy hub and civilization flags from the [AoE4 World overlay](https://github.com/aoe4world/overlay/tree/905c0119ed947154f5dccc65253de2556aba4900/src/assets/flags). Age of Empires IV © Microsoft Corporation. AoE4 Hub was created under Microsoft's [Game Content Usage Rules](https://www.xbox.com/en-US/developers/rules) using assets from Age of Empires IV. Microsoft does not endorse or sponsor AoE4 Hub.
