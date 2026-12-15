# edicto

Watches the BOE's [Tablón Edictal Único](https://www.boe.es/notificaciones/) for notices that
name your number plates or a person's DNI/NIE, and tells you on Telegram. A fine lands there
when the letter could not be delivered, and from then on it counts as notified whether you
read it or not.

Go, no dependencies, CalVer tag on every push to main.

## How it searches

The TEU's full-text search reads the notices' PDFs, and any administration in Spain publishes
there: city councils, the DGT, the Servei Català de Trànsit. A search finds whole tokens only, so
`1234ABC` never finds a notice that prints `1234 ABC`. Every plate is searched three ways:

| Plate | Queries |
| :--- | :--- |
| `1234ABC` | `1234ABC`, `"1234 ABC"`, `"1234-ABC"` |
| `B1234XY` | `B1234XY`, `"B 1234 XY"`, `"B-1234-XY"` |

DNI/NIE are searched the same way (`12345678Z`, `"12345678 Z"`, `"12345678-Z"`), which also
catches the notices that list a fine by its holder alone, without the plate. A DNI/NIE is
checked against its control letter before it is stored.

## Privacy

- The state file (`state.json`) is AES-256-GCM encrypted with `EDICTO_STATE_KEY`; a plaintext
  file from an older version is encrypted on start.
- Telegram never gets a full DNI/NIE: messages show `*****678Z`, buttons carry a keyed ref, and
  the owner's own message that typed it is deleted from the chat, a mistyped one too.
- Logs and stored errors name nothing: a failed search is "búsqueda 2", and network errors drop
  the URL with the query.
- The full DNI/NIE leaves the service only as the BOE search itself, over HTTPS.

The search covers the recent notices only; older ones are in the TEU's history, which this
does not read.

## Telegram

It shares a bot through [switchboard](https://github.com/PlatanosVerdes/switchboard): the
`edicto_` commands and buttons come to `POST /telegram/update`, and the menu is read from
`GET /telegram/commands`. Typed answers carry no command, so edicto must be switchboard's
fallback; it ignores plain text unless it has just asked something. It answers one chat only.

| Command | |
| :--- | :--- |
| `/edicto_lista` | Plates and people, each with rename and remove buttons, plus Add and Search now |
| `/edicto_alta` | Asks for a plate or DNI/NIE and an optional name; `/edicto_alta 1234ABC Coche` skips the question |
| `/edicto_buscar` | Checks everything now |

Anything new is searched at once, on the same message that asked for it. Removing one asks first.
Each notice is sent once, on a message of its own with a button to its PDF. The daily check runs
at `EDICTO_CHECK_AT`, at start if today's was missed, and retries hourly up to three times before
reporting the failure.

## Config

| Variable | |
| :--- | :--- |
| `EDICTO_TELEGRAM_TOKEN` | Bot token |
| `EDICTO_TELEGRAM_CHAT` | The one chat it answers and writes to |
| `EDICTO_STATE_KEY` | 32 bytes in base64 (`openssl rand -base64 32`); required |
| `EDICTO_CHECK_AT` | Daily check, local time, default `09:00` |
| `EDICTO_DATA` | State directory, default `/data` |
| `EDICTO_PORT` | HTTP port, default 8000 |
| `EDICTO_LOG_JSON` | `1` for JSON logs |
| `TZ` | Time zone for `EDICTO_CHECK_AT` |
