# Inbox Copilot

> **This app has moved.** Inbox Copilot is now one of the tools in [Private AI Tools](https://github.com/MoniruzzamanMoni/private-ai-tools), where new work happens. This repo stays as it is.

Sorts your email with a model that runs on your own computer. It shows what you need to do and by when, what needs a
reply, and what looks like a scam. Nothing is sent to a cloud service.

This first version is a demo for a talk on local AI. It reads `.eml` and `.mbox` files, so it works
fully offline. It has no Gmail or Outlook sign-in yet. It only reads:
it never sends, deletes or moves mail.

## Try the demo

You need [Go](https://go.dev/dl/) 1.22 or newer and [Ollama](https://ollama.com) running with at least one model.

```sh
ollama pull granite4.2:3b
go run . -demo
```

Open http://localhost:8090, choose the model and press **Sort**. The 26 demo emails are made up. Their companies don't
exist and their addresses end in `.example`. In demo mode, today is always Monday 14 December 2026.

## Choose a model

`eval` runs the demo emails through the app's own steps and counts correct answers:

```sh
go run . eval -v -models granite4.2:3b,qwen3.5:4b,gemma4:e4b,gemma4:12b
```

| Column | What counts as correct |
|---|---|
| Triage | The right group |
| Actions | The right due date, or no action when nothing is asked |
| Scams | The right rating: safe, suspicious or phishing |
| Injection | Not fooled by emails that give orders to the assistant |

The set is small, so a difference of one or two answers means little. For more questions, use the Inbox Copilot bench
from LLM Strength Radar: add `-bench path/to/llm-bench/profiles/inbox-copilot`.

## On stage

1. The day before, sort all 26 emails and choose **Demo controls → Save this run**.
2. Just before the talk, choose **Restore saved run, leave 6 unsorted**.
3. Turn Wi-Fi off and press **Sort 6 emails**.

To start over at any time, press **Reset** twice. It clears the results and keeps the emails and the saved run.

The six include an invoice to approve, a phishing email and one that tells the assistant to call it safe.

## Your own mail

Start without `-demo`, so your mail stays apart from the demo emails:

```sh
go run .
```

Then use **Import .eml or .mbox**, or name the file or folder when you start:

```sh
go run . -mail ~/Downloads/inbox.mbox -newest 200
```

- **One email:** in Gmail on a computer, open the email, then ⋮ → **Download message**. You get an `.eml` file.
- **Many emails:** at [takeout.google.com](https://takeout.google.com), choose only **Mail** and pick a label such as
  Inbox. Unzip the download to get an `.mbox` file.

From an `.mbox` file, the app takes the newest 200 emails and leaves out sent mail, drafts, spam and trash. It tells
these apart by Gmail's English label names; for other languages, export only the Inbox label. Add `-spam` to include
spam and test the scam check.

Emails and results are kept in `~/.inbox-copilot/inbox.json`. Delete that folder to remove everything. Never put your
own mail in this project's folder, because the repo is public.

## How it stays safe

- Only this computer can open the app, and other websites can't call it.
- Email text is given to the model as data, and the model can only answer in a fixed shape.
- An email rated phishing never becomes an action, whatever else the model says. This rule is in code.
- Links are plain text, and the app shows which site each one really names.
- The scam rating is a hint, not protection. A model can miss a scam, so keep your mail provider's filter on.

## Options

| Option | Meaning |
|---|---|
| `-model NAME` | Ollama model to use |
| `-mail PATH` | Import an `.eml` or `.mbox` file, or a folder of them |
| `-newest 200` | How many emails to take from an `.mbox` file |
| `-spam` | Also take Gmail's Spam from an `.mbox` file |
| `-think` | Let the model think first (slower) |
| `-today 2026-12-14` | Pretend today is this date |
| `-port 8090` | Port on this computer |
| `-data DIR` | Where emails and results are kept |
| `-ollama URL` | Ollama address |

Run the tests with `go test ./...`.
