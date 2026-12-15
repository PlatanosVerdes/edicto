# edicto

Watches the BOE's [Tablón Edictal Único](https://www.boe.es/notificaciones/) for notices that
name your number plates, a person's DNI/NIE or a file number, and tells you on Telegram. A fine lands there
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

A person needs a name and surnames, and is also searched by name in the two orders notices use
(`"Ana Pérez Gil"`, `"Pérez Gil Ana"`; the search ignores case, accents and commas, not order).
That finds notices that hide the DNI, but a name is not unique, so those come as possible
matches to check in the PDF.

A file number (`2026SACH1234567`, `2026/123456`) is searched exactly as written: the search keeps
`/` inside a word. It follows a fine you already have through its resolution, enforcement and
seizure. Short numbers repeat across administrations.

## Privacy

- The state file (`state.json`) is AES-256-GCM encrypted with `EDICTO_STATE_KEY`; a plaintext
  file from an older version is encrypted on start.
- Telegram never gets a full DNI/NIE or surnames: messages show `*****678Z Ana P.G.`, buttons
  carry a keyed ref, and the owner's own message that typed them is deleted from the chat, a
  mistyped one too.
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
| `/edicto_lista` | Vehicles, people and files, each with search, rename and remove buttons, plus Add and, with more than one, Search all |
| `/edicto_alta` | Asks what to watch (vehicle, person or file) and then for it; `/edicto_alta 1234ABC Coche`, `/edicto_alta 12345678Z Ana Pérez Gil` or `/edicto_alta expediente 2026/123456` skip the questions |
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
