# JSON output

Every command of the four tools that prints a result takes `--format json` (or the tool's
`<TOOL>_FORMAT=json`). The shapes are a stable contract for scripts: a breaking change to
a field name or shape is called out in [RELEASE.md](../RELEASE.md).

## Shared by the four tools

- Results go to stdout, one JSON document per command, or JSON Lines for streaming
  commands (`client monitor`, `client ping`, `server start`). Progress and diagnostics go
  to stderr.
- Field names are snake_case. Repeated rows are arrays of objects, empty rather than
  `null`.
- A row that failed carries an `error` object with `kind`, `code` and `message`; it is
  omitted when the row is fine. A row's `error` object never has `recovery` (below).
- A floating point number JSON has no number for, a NaN or an infinity that a station or
  device sent, is `null`, and a `non_finite` field next to it names it: `"NaN"`, `"+Inf"`
  or `"-Inf"`. Text and table output show the same name. `non_finite` is omitted for every
  other value, and the command goes on: a stream keeps streaming. Where each tool puts it
  is in its reference below.
- A fatal error is one object on stdout and nothing else:

  ```json
  {"error": {"kind": "timeout", "code": "request_timeout", "message": "..."}}
  ```

  `kind` decides the exit code, `code` is stable for machines, `message` is for people.
  The values are listed in [exitcodes.md](exitcodes.md).

  The error object has one optional field, `recovery` (a string, since v0.14.0). Only
  iec104ctl `client monitor --standby-url --no-reconnect` writes it, when no connection
  of the redundancy group is left (`kind` `transport`, `code` `connection_lost`, exit
  `4`): the recovery state of the group at that moment (go-iec60870-5 `Group.Status`).
  `"takeover"` (a standby is established and data transfer is being started on it),
  `"authenticating"` (one is in its TLS handshake), `"connecting"` (one is being dialed
  or started) and `"waiting"` (for the next attempt) mean the group was still
  recovering; `"stopped"` means it had stopped and recovers nothing; `"not-needed"`
  means a connection had data transfer started again by the time the state was read.
  The field is omitted from every other error object, of all four tools; a script
  treats it as absent unless it is there
  ([iec104ctl/json-output.md](iec104ctl/json-output.md)). This holds also for an error
  found before the command runs: an unknown flag, a missing required flag, or an
  environment variable that does not parse is one JSON object on stdout when the command
  line has `--format json` (or `--format=json`) or `<TOOL>_FORMAT=json` is set.

## Per tool

| Tool | Reference |
|------|-----------|
| iec101ctl | [iec101ctl/json-output.md](iec101ctl/json-output.md) |
| iec102ctl | [iec102ctl/json-output.md](iec102ctl/json-output.md) |
| iec103ctl | [iec103ctl/json-output.md](iec103ctl/json-output.md) |
| iec104ctl | [iec104ctl/json-output.md](iec104ctl/json-output.md) |
