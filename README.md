# Inbox Copilot

Sorts your email with a model that runs on your own computer. It shows what you need to do and by when, what needs a
reply, and what looks like a scam. Nothing is sent to a cloud service.

This first version is a demo for a talk on local AI. It reads `.eml` files; Gmail and Outlook come later. It only reads:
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

The six include an invoice to approve, a phishing email and one that tells the assistant to call it safe.

## Your own mail

```sh
go run . -mail ~/some-folder-with-eml-files
```

Emails and results are kept in `~/.inbox-copilot/inbox.json`. Delete that folder to remove everything.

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
| `-think` | Let the model think first (slower) |
| `-today 2026-12-14` | Pretend today is this date |
| `-port 8090` | Port on this computer |
| `-data DIR` | Where emails and results are kept |
| `-ollama URL` | Ollama address |

Run the tests with `go test ./...`.
