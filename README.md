# edicto

Watches the BOE's [Tablón Edictal Único](https://www.boe.es/notificaciones/) for notices that
name your number plates, and tells you on Telegram. A fine lands there when the letter could not
be delivered, and from then on it counts as notified whether you read it or not.

Go, no dependencies, CalVer tag on every push to main.

## How it searches

The TEU's full-text search reads the notices' PDFs, and any administration in Spain publishes
there: city councils, the DGT, the Servei Català de Trànsit. A search finds whole tokens only, so
`1234ABC` never finds a notice that prints `1234 ABC`. Every plate is searched three ways:

| Plate | Queries |
| :--- | :--- |
| `1234ABC` | `1234ABC`, `"1234 ABC"`, `"1234-ABC"` |
| `B1234XY` | `B1234XY`, `"B 1234 XY"`, `"B-1234-XY"` |

Some notices list only the NIF, without the plate. For those, turn on the BOE's own NIF alert
(*Alerta de anuncios de notificación*, needs Cl@ve).

The search covers the recent notices only; older ones are in the TEU's history, which this
does not read.

## Telegram

It shares a bot through [switchboard](https://github.com/PlatanosVerdes/switchboard): the
`edicto_` commands and buttons come to `POST /telegram/update`, and the menu is read from
`GET /telegram/commands`. Typed answers carry no command, so edicto must be switchboard's
fallback; it ignores plain text unless it has just asked something. It answers one chat only.

| Command | |
| :--- | :--- |
| `/edicto_lista` | The plates, each with rename and remove buttons, plus Add and Search now |
| `/edicto_alta` | Asks for a plate and an optional name; `/edicto_alta 1234ABC Coche` skips the question |
| `/edicto_buscar` | Checks every plate now |

A new plate is searched at once, on the same message that asked for it. Removing one asks first.
Each notice is sent once, on a message of its own with a button to its PDF. The daily check runs
at `EDICTO_CHECK_AT`, at start if today's was missed, and retries hourly up to three times before
reporting the failure.

## Config

| Variable | |
| :--- | :--- |
| `EDICTO_TELEGRAM_TOKEN` | Bot token |
| `EDICTO_TELEGRAM_CHAT` | The one chat it answers and writes to |
| `EDICTO_CHECK_AT` | Daily check, local time, default `09:00` |
| `EDICTO_DATA` | State directory, default `/data` |
| `EDICTO_PORT` | HTTP port, default 8000 |
| `EDICTO_LOG_JSON` | `1` for JSON logs |
| `TZ` | Time zone for `EDICTO_CHECK_AT` |
