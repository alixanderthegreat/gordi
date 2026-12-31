# Gordi

A coding assistant for the terminal, built to work well with local models.

Gordi talks to any OpenAI-compatible endpoint: a model server on your own hardware, a gateway,
or a hosted API. It also works with Claude and OpenAI's models through their APIs. It reads and
edits files, runs commands, and searches code and the web, through a set of tools it calls on
its own, asking first when a call needs your say.

Small models drift, repeat themselves and claim work they didn't do. Much of Gordi exists to
catch that in code, before it reaches you:

- **A repeated call stops the turn.** The same call made again within the last three, with the
  same answer, is marked. A few in a row end the turn instead of letting it go round.
- **A refused call sent again stops the turn too.** When your rules refuse a call, the model is told
  not to retry it. If it does all the same, a few in a row end the turn.
- **Rewriting a file with the content it already holds is caught.** The model is told plainly,
  and it counts as a repeat.
- **A reply that ends on "next, I'll…"** after real work gets one nudge to do the step or report.
- **Invalid tool input** gets the tool's expected shape back. Three bad calls in a row end the
  turn.
- **A response the server failed to parse into a call** is retried with a note, not shown as an
  answer.
- **A file must be read before it's edited.** An edit that doesn't match gives the closest line.
- **Waiting is the program's job, not the model's.** A command still running after a minute goes
  on in the background, and so does one you type over, so Gordi reads your message now. Its end is
  reported to the model, even after its turn is over. Ctrl+B sends a running command there, Esc
  stops it, and `/jobs` lists and stops them. They end when Gordi does.
- **An unknown tool fails at once,** without asking your permission for something that can't
  run.

## Install

Gordi needs Go 1.27 or newer. An older Go (1.21 on) fetches that toolchain itself, unless
`GOTOOLCHAIN=local` stops it.

```sh
go install github.com/alixanderthegreat/gordi/cmd/gordi@latest
```

or from a checkout, `go install ./cmd/gordi`.

`gordi doctor` checks the setup: config, endpoint, voice, tools.

### Windows

Gordi runs on Windows itself; it has been tried on Windows 11, in Windows Terminal. Install it as above; `go install` puts `gordi.exe` in
`%USERPROFILE%\go\bin`. Where this page says `~`, read `C:\Users\you`: the config is
`C:\Users\you\.config\gordi\config.json`.

- **Commands run in PowerShell**: version 7 when it is installed, else the 5.1 that Windows has. The model is told which.
  [Permission rules](#permissions) for them are still written for the `bash` tool, and match in upper or lower case.
- **Script files** (`.ps1`) are refused by Windows until you allow them, and Gordi keeps to that. A tool that comes as one,
  such as `npm`, may need its `.cmd` name: `npm.cmd`.
- **For Linux commands**, run the Linux Gordi inside WSL.
- **Alt+V pastes a picture** you copied. Windows Terminal keeps Ctrl+V for itself, and pastes only text with it.
- **`web_fetch` renders pages in Edge**, or in Chrome when it is installed.
- **Voice** uses the default microphone and speakers.

## Configure

Gordi reads `~/.config/gordi/config.json`. For a local OpenAI-compatible server:

```json
{
  "base_url": "http://127.0.0.1:8080/v1",
  "api_key": "anything-the-server-accepts",
  "model": "your-model",
  "context_window": 32768
}
```

Set `context_window` to the model's real context length: compaction is measured against it.

For a hosted API, set `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`, or run `gordi` and use `/login`.
`GORDI_MODEL` and `GORDI_BASE_URL` override the model and the endpoint.

| Key | Meaning |
|---|---|
| `base_url`, `api_key`, `provider`, `model` | the endpoint and the model |
| `max_tokens` | the most a single reply may write |
| `context_window` | the model's whole context, in tokens |
| `compact_at` | the size, in tokens, at which the history is summarized; unset, 75% of `context_window` less `max_tokens`; never over 90% of it |
| `permission_mode` | where a session starts: `default`, `accept-edits`, `bypass` or `plan` |
| `theme` | `dark`, `light` or `auto` |
| `voice_mode` | `auto`, `on` or `off`; unset means no voice on this machine |
| `stt_model`, `speech_model`, `speech_voice` | voice: transcription and speech go to the endpoint's `/audio/transcriptions` and `/audio/speech` (defaults `whisper-1`, `tts-1`) |
| `live_voice` | the voice of `/live`, one the live model has; unset, its own |
| `suggest_next` | show your likely next message as ghost text; Tab takes it |
| `compaction_ledger` | with `suggest_next`, the same request also notes what each turn did; a compaction they cover merges the notes instead of rereading the history |
| `compress_output` | run commands through [rtk](https://github.com/rtk-ai/rtk) when it knows them, so the model reads a summary |
| `answer_tools` | tools whose results are answers to read whole, not cut to a line |
| `telemetry_url` | a server to send usage events to (counts, durations, tool names; never prompts or replies); nothing is sent when unset |
| `recall` | put the library's hits for each message ahead of it; off unless `true` (see [Network](#network)) |
| `library_url` | the library that recall and `?` search; unset, `base_url`'s host with `/library` |
| `library_cli` | the library's command-line client, which `+` and `-` run; unset, `library` when it's on `PATH` |
| `mcp_servers` | MCP servers to connect: `name`, `transport` (`stdio`, or `http` for plain HTTP JSON-RPC; `sse` is read as `http`), `command`/`args` or `url`, `env` |

Instructions go in `GORDI.md` files: the machine's in `~/.config/gordi/GORDI.md`, then each
directory's from your home down to where you work. They're part of the system prompt, which
stays the same from turn to turn so a server's prompt cache can reuse it.

Skills are folders holding a `SKILL.md` whose frontmatter has a `name` and a `description`:
yours in `~/.config/gordi/skills/`, a project's in `.gordi/skills/`. Gordi lists them in its
prompt and reads one when it applies.

## Use

```sh
gordi                              # the terminal UI
gordi -prompt "fix the failing test in ./parser"   # one prompt, printed, then exit
gordi -prompt "..." -atif run.json  # the same, and the run written down as an ATIF trajectory
gordi -session <id>                # resume a session
```

In the UI, a line's first character says where it goes:

| Starts with | Goes to |
|---|---|
| nothing, or `>` | the model |
| `?` | a search of the library, with no model call; the hits go with your next message |
| `@` | a web search, the same way; the query leaves your machine |
| `!` | the shell; the output goes to the model at once, and the model replies |
| `/` | a Gordi command, listed below |
| `.` | the conversation, as your words, with no model call; your next message carries it (`./` and `..` are plain text) |
| `+` | the library, as a note, or as a file when it names a `.md` or `.txt` |
| `*` | a private note, in Gordi's journal only |
| `-` | takes a note out, by name or title: a private one first, else the library's |

To send the model a message that starts with one of these, such as a `- ` list, put `>` first.

The keys:

- **Enter** sends; **Alt+Enter** adds a new line; **Ctrl+U** clears the input.
- A message typed while Gordi works goes to it at its next step.
- **Ctrl+O** shows every tool call in full; edits are shown as diffs.
- **Ctrl+T** shows the model's thinking in full.
- **Ctrl+Y** copies the last answer's code blocks, or the whole answer when it has none.
- **Dragging** the mouse selects, in the chat and in the Ctrl+O and Ctrl+T views, and letting go copies: the text as it was
  written, without the line breaks and indents that only fit it to the window. Hold the mouse past the edge to scroll. Two
  clicks take a word (a path or a URL is one), three the whole line. Over SSH the copy goes to your terminal's clipboard,
  if the terminal allows it (OSC 52). **Shift+drag** is still the terminal's own selection.
- **Ctrl+V** or **Alt+V** pastes text, or a picture you copied (on Windows; on Linux with `xclip` or `wl-paste`). A long paste shows as one line and is
  sent whole.
- **Ctrl+P** opens or closes the drawer above the input.
- **Shift+Tab** cycles the permission mode.
- **Tab**, on an empty input, takes the suggested next message (with `suggest_next`).
- `:name:` types an emoji; after `:` and two letters, matches show to pick from.
- **Ctrl+R** records a spoken message, and replies can be spoken back (on Linux with `pw-record` and `pw-play`, or `arecord` and
  `aplay`; Windows needs nothing more).
- **Esc** stops the turn, or stops the speech.
- A path to an image in your message attaches the image.
- "Look at my screen": the model can take a screenshot, of everything or of one window, even one behind others. It asks
  you first. This needs Windows or an X11 desktop (not Wayland), and a model that reads images.
- A path to a video (mp4, m4v, mov, webm, mkv or avi, up to 10 minutes) attaches the video, and what is said in it if you
  have set `stt_model`. This needs `ffmpeg` installed, and a model and server that take video, such as Qwen4 on
  [goin](https://github.com/alixanderthegreat/goin).

The commands:

| Command | Does |
|---|---|
| `/help` | every command and key |
| `/login` | sign in to Anthropic or OpenAI with an API key |
| `/model`, `/config`, `/theme`, `/voice` | change settings for the session |
| `/status`, `/cost`, `/card` | what the session is using, and what its prompt holds |
| `/brain` | what Gordi knows |
| `/jobs`, `/jobs stop N` | list the background commands, or stop one |
| `/live`, `/live headphones`, `/live off`, `/live learn`, `/live forget` | talk with a voice while Gordi works ([below](#talking-live)) |
| `/screenshot`, `/screenshot NAME` | put a picture of the screen in your message, or of the window with that in its title or program name |
| `/clear`, `/compact` | start over, or summarize the history now |
| `/session list\|save\|load` | saved sessions (`/session-list` is short for `/session list`) |
| `/mcp` | connect, add or remove MCP servers |
| `/init` | write `.gordi/settings.json` for this project |
| `/exit`, `/quit` | leave Gordi |

### Talking live

`/live` opens the microphone, and a model that hears and speaks at once talks with you. It is a voice in front of Gordi: it can
give Gordi a task, ask how it goes and stop it, and it tells you what came of it. Gordi does the work, in the same session.

- **Permission is given at the keyboard**, never by voice. In a mode that doesn't ask, what the voice understood may run at once.
- **With speakers**, the voice hears nothing while it speaks, so that it doesn't hear itself; Esc cuts it short. With
  `/live headphones` you can talk over it.
- **`/live learn` records your voice**, about ten seconds of reading. If the server can keep to one person, as goin can, it then
  hears only you, and you can talk over it without headphones. Somebody who sounds like you may still get through. The
  recording stays in `~/.local/share/gordi/live-voice.wav`, which only you can read, until `/live forget`.
- **`live_voice`** in `config.json` is the voice it speaks in, one of the server's.
- **It needs** a model that talks live at your endpoint's `/realtime`, such as MiniCPM-o 5.5 on
  [goin](https://github.com/alixanderthegreat/goin); `voice_mode` set; and PipeWire or `alsa-utils`. It doesn't work on Windows yet.

### In T3 Code, Zed and other programs

`gordi acp` speaks the [Agent Client Protocol](https://agentclientprotocol.com) over stdin and stdout, so a program that
runs ACP agents can run Gordi: same model, same rules, same sessions. In T3 Code, open **Settings → Providers → Add
provider → Show more → Local ACP command**, and enter the full path of `gordi` as the command and `acp` as its argument.

- **Permissions are the program's.** Each call that needs a yes is asked there, and `permission_mode` in the config isn't used. Your
  [permission rules](#permissions) hold as they do anywhere else.
- **Sessions** are saved with the rest: `gordi -session <id>` opens one in the terminal.
- **The program's own MCP servers** aren't connected, because every tool's description is in every prompt and a small model
  pays for it. `gordi acp -client-mcp` connects the ones that run as a command.
- **Not here:** background jobs, voice, and choosing another model.

## Permissions

A call that changes something or leaves the machine asks first, unless the mode or a rule says
otherwise:

| Mode | Behaviour |
|---|---|
| `default` | reading and searching local files goes ahead; edits, commands, the web and MCP tools ask |
| `accept-edits` | edits go ahead too; the rest still asks |
| `bypass` | nothing asks, unless a rule says to |
| `plan` | nothing runs; Gordi says what it would do |

With a command, Gordi shows why the model runs it, in the model's own words, when it gives a reason. The box that asks has
the whole command first and the reason under it: the command is what you allow.

Rules in `~/.config/gordi/settings.json` and a project's `.gordi/settings.json` allow, deny or
ask by tool, and by text the call's input contains. The user's file is read first, so a project
can't allow what you denied. An ask rule asks in every mode, bypass included: use one for the
commands that send anything off the machine.

```json
{
  "rules": [{ "tool": "bash", "pattern": "git push", "decision": "ask" }],
  "blockedTools": ["web_fetch"]
}
```

## Long sessions

When the history nears the context window, Gordi summarizes the oldest part in place. It asks
the model at the end of the same conversation, so a prompt cache serves the history, and keeps
the recent messages whole. Each summary is added as a section. Exact details are carried word
for word: paths, addresses, numbers, decisions. The addresses and links you typed are copied by
code.

## Network

Gordi reaches what you configure, what the model's tools call, and, for a `?` search, the Gitea
you're logged in to with `tea`:

- **Models**: the endpoint in `base_url`, or Anthropic's or OpenAI's API.
- **web_search**: DuckDuckGo, with no key; Brave's search API instead when `BRAVE_API_KEY` is
  set. `web_fetch` fetches the pages the model asks for.
- **web_fetch** renders a page in a headless Chromium when one is on `PATH` (`chromium`,
  `chromium-browser`, `google-chrome`), or on Windows in Chrome or Edge, or in the one `GORDI_BROWSER` names; `GORDI_BROWSER=off` keeps
  it to plain HTTP. The page's scripts run, so each fetch gets a throwaway profile (no cookies, no
  logins), downloads are refused, the browser is killed after 30 s at most, and the page's own
  requests may not reach loopback or private addresses unless the URL you fetched is on that host.
  The model gets the page's main text in parts, with the page's script URLs; `raw` returns a body as
  served.
- **Search**: a line starting with `?` goes to the library service, at the same address as recall
  but whether or not recall is on. When there is such an address and `~/.config/tea/config.yml`
  has a default login, the query also goes to that Gitea's issue search, with that login's token.
  It only reads. A line starting with `@` goes to the web search above.
- **Notes**: `+` and `-` run the library's client (`library_cli`), which reaches whatever it is set
  up to. A private note (`*`) never goes to the library, but a `?` search that finds it sends it to
  the model with your next message.
- **Telemetry**: off unless `telemetry_url` is set; then counts, durations and tool names go
  to its `/events`, never prompts or replies. `GORDI_TELEMETRY=off` turns it off regardless.
- **Voice**: recordings and the text to speak go to the configured endpoint's audio API. With `/live` on, what the
  microphone hears goes there all the time, and so do Gordi's answers; the screen says so while it is on. A recording of your voice (`/live learn`)
  goes along at the start of each talk, to a server that says it can use one.
- **Recall**, the automatic lookup: off unless `"recall": true` is in `config.json`. `GORDI_RECALL=1` or `0` overrides it
  for one session. Each message you send then goes, as a search query, to a library service
  (`library_url` or `GORDI_LIBRARY_URL`, else `base_url`'s host with `/library`). Its hits, meaning
  code in this repository and what was said in past sessions, are put ahead of the message as
  context. They're one part of the cue card, so `/card` shows what they cost. If the library is
  unreachable, the turn goes ahead without them.

## Files

- `~/.config/gordi/`: config, `GORDI.md`, skills, permission rules, UI preferences.
- `.gordi/` in a project: its settings, permission rules, skills and the todo list.
- `~/.local/share/gordi/`: sessions, memory, saved API keys, logs.

Environment variables are `GORDI_*`.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) says how to send a change.

## License

Apache License 2.0. See [LICENSE](LICENSE).

Credits: the pixel gopher is drawn after the Go gopher, designed by Renée French and licensed
under CC BY 4.0.

Gordi isn't affiliated with or endorsed by Anthropic. It works with Claude through Anthropic's
API.
