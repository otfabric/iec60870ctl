# `--format json` field conventions

These conventions are a **stable contract** for scripting. Field names are snake_case. A breaking change to a name or shape is called out in the release notes.

## General

| Concept | JSON fields |
|--------|-------------|
| Station | `target`: the URL of the station (`tcp://host:2404`, `tls://host:19998`) |
| Common address | `ca` (number) |
| Information object address | `ioa` (number) |
| Type identification | `type` (name, `"M_ME_NC_1"`) and `type_id` (number, `13`) |
| Cause of transmission | `cause` (name, `"spontaneous"`) and `cot` (number, `3`) |
| Times | RFC 3339 with milliseconds. `timestamp` is the time tag of an object, in the zone `--timezone` names; `received_at` is when a value arrived, in UTC |
| Durations | `duration_ms`, `rtt_ms` (numbers, milliseconds with fractions) |
| Repeated rows | `points`, `rows`, `steps`, `stations`, `entries`, `devices`: **arrays of objects**, empty arrays rather than null |
| A row that failed | `error` object (`kind`, `code`, `message`); omitted when the row is fine |
| Fatal error | one object `{"error": {"kind", "code", "message"}}` on stdout, nothing else; see [exitcodes.md](../exitcodes.md). Optional `recovery` (string) only when `client monitor --standby-url --no-reconnect` ends because no connection of the redundancy group is left: see [Streams and stderr](#streams-and-stderr) below; omitted otherwise |

## Point

One information object as a station reported it. Used by `client interrogate`, `counters`, `read` and `monitor`.

| Field | Meaning |
|-------|---------|
| `ca`, `ioa`, `type`, `type_id`, `cause`, `cot` | as above |
| `value` | boolean for single points and single commands; string for double points (`"off"`, `"on"`, `"intermediate"`, `"indeterminate"`) and step commands (`"higher"`, `"lower"`); number for everything else; `null` for a type without a value, and for a floating point value JSON has no number for (see `non_finite`) |
| `non_finite` | `"NaN"`, `"+Inf"` or `"-Inf"` for a short floating point value (a measured value, set point or parameter) that is NaN or infinite; `value` is then `null`, and text and table output show the same name. Omitted for every other value. The command goes on: `client interrogate` and `client read` list the point, `client monitor` keeps streaming |
| `quality` | `"good"`, or the set flags joined with `\|` (`"NT\|IV"`; flags `OV`, `BL`, `SB`, `NT`, `IV`, and `EI` for protection events). Omitted for types without a quality descriptor |
| `timestamp`, `timestamp_invalid` | the time tag, for types that carry one (`…_TA_1`, `…_TB_1` and so on); `timestamp_invalid` when the IV bit of the time tag is set |
| `negative`, `test` | the P/N and T bits of the ASDU; omitted when not set |
| `originator` | originator address; omitted when 0 |
| `attributes` | what only some types carry: `raw` (the 16-bit value of a normalized value), `transient` (step position), `sequence`, `carry`, `adjusted` (integrated total), `elapsed_ms`, `duration_ms`, `operating_ms` (protection events), `changed` (packed single points), `qualifier`, `select` (commands), `time_substituted`, `summer_time` (time tag) |
| `received_at` | streams (`client monitor`) only |

## Results

| Command | Shape |
|---------|-------|
| `client interrogate`, `client counters` | `target`, `ca`, `request` (`"interrogation"` or `"counter-interrogation"`), `group`, `freeze` (counters), `duration_ms`, `received` (objects the station sent), `count` (objects listed after `--type` / `--ioa`), `points` |
| `client read` | `target`, `ca`, `requested`, `failed`, `rows`: `ioa` and either `point` or `error` |
| `client monitor` (stream) | one **Point** per line (JSON Lines), written as it arrives. Connection state and the summary go to stderr as text |
| `client command` | `target`, `ca`, `ioa`, `type` (the type sent, `"C_DC_NA_1"` or `"C_DC_TA_1"`), `value`, `mode`, `qualifier` (a name for single, double and step commands: `"none"`, `"short"`, `"long"`, `"persistent"`, or the number of a reserved value; the number QL for set points), `steps`: `step` (`"select"`, `"execute"`, `"cancel"`, `"termination"`), `result` (`"confirmed"`, or `"received"` / `"not-received"` for the termination), `rtt_ms` |
| `client clock`, `client reset` | `target`, `ca`, `request` (`"clock-synchronization"` or `"reset-process"`), `time` or `qualifier`, `rtt_ms` |
| `client parameter` | `target`, `ca`, `ioa`, `type` (`"P_ME_NA_1"`, `"P_ME_NB_1"`, `"P_ME_NC_1"` or `"P_AC_NA_1"`), `value` (the parameter value sent; omitted for `P_AC_NA_1`), `qualifier` (`"threshold"`, `"smoothing"`, `"low-limit"`, `"high-limit"`; for `P_AC_NA_1` `"loaded"`, `"object"` or `"cyclic"`), `rtt_ms` |
| `client ping` (stream) | one object per test (JSON Lines): `seq` (1-based), `timestamp`, `method` (`"testfr"` or `"command"`), `rtt_ms`, and `error` on a failed test. The summary goes to stderr as text |
| `client scan` | `target`, `method`, `probed`, `found`, `duration_ms`, `stations`: `ca`, `status` (`"found"`, `"refused"`), `objects`, `types` (`type`, `count`), `error` |
| `client file list` | `target`, `ca`, `ioa`, `count`, `entries`: `ioa`, `name`, `length`, `timestamp`, `directory`, `active` |
| `client file get`, `client file put` | `target`, `ca`, `direction` (`"download"` or `"upload"`), `ioa`, `name`, `length`, `sections` (upload), `sha256`, `path`, `duration_ms` |
| `client types` | `count`, `types`: `id`, `name`, `description`, `direction` (`"monitor"` or `"control"`), `time_tag`, `decoded` |
| `discover` | `subnets`, `ports`, `hosts` (addresses probed), `found`, `duration_ms`, `devices`: `ip`, `port`, `status` (`"iec104"` or `"open"`), `rtt_ms` |
| `version --json` | one line, keys in this order: `name`, `version` (no leading `v`; `"dev"` for a build without one), `tag` (`""` for a build that is not a release), `commit` (`"unknown"` when not recorded; `-dirty` for a modified tree), `built` (RFC 3339 UTC, or `"unknown"`), `libraries` (the OT Fabric libraries the binary is built on, sorted: `name`, `version`; `[]` when none), `go`, `platform` (`os/arch`). Every key is always present. `IEC104CTL_FORMAT=json` gives the same |
| `server start` (stream) | one event per line (JSON Lines): `timestamp`, `event`, and where they apply `remote`, `group` (the redundancy group of the connection, on `connected`, `started`, `stopped` and `disconnected`, when the station declares groups), `ca`, `ioa`, `type`, `value`, `non_finite` (in place of `value` for a set point that is NaN or infinite: `"NaN"`, `"+Inf"` or `"-Inf"`; such a set point is refused), `detail`. Events: `listening`, `connected`, `started`, `stopped`, `disconnected`, `refused`, `secured`, `security-refused`, `interrogation`, `counter-interrogation`, `read`, `command`, `parameter`, `clock`, `reset`, `test`, `directory`, `file-sent`, `file-received`, `stopping`. With `--secure`: `secured` when a controlling station has associated (`detail`: its AIM, certificate subject, the AIS and MAC algorithm), `security-refused` when an association is refused (`detail`: the AIM, the security event and why), and `refused` for a request the roles do not permit; these carry no `remote`. `parameter` is a parameter the station confirmed (`detail`: `"loaded: threshold"` and the other kinds, or `"activated: loaded parameters"`, `"activated: object parameter"`, `"activated: cyclic transmission"`); a refused one is a `refused` event. `reset` with the qualifier `events` has the `detail` `"pending events: N with time tag cleared"`: the queued events with a time tag it removed from the queue (IEC 60870-5-101:2003 7.2.6.27) |

## Streams and stderr

- With `--standby-url`, `target` of a result is the connection of the redundancy group the command ran on. `client monitor` writes `monitor: switchover: data transfer on <url>` on stderr, and its summary counts the switchovers. When no connection of the group is available it writes `monitor: switchover: no connection of the redundancy group is available; recovery: <state>` on stderr ([usage](usage.md#redundant-connections)); with `--no-reconnect` it then ends with exit `4` (`connection_lost`), and the JSON error object has `recovery`: `"takeover"`, `"authenticating"`, `"connecting"` or `"waiting"` (the group was still recovering), `"stopped"` (it had stopped and recovers nothing) or `"not-needed"` (a connection had data transfer started again by the time the state was read). `recovery` is optional: no other error object has it, and a row's `error` object never does.

- A streaming command writes **compact** JSON, one object per line; every other command writes **one** indented JSON document.
- Progress, connection state, summaries and the `--debug` frame trace go to **stderr**, as text, in every format. stdout holds nothing but the result.
- `client file get --output -` is the exception that proves the rule: the file content takes stdout, and the result goes to stderr.
