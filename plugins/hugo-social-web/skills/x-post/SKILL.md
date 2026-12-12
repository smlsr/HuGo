---
name: x-post
description: Compose and publish a post on X (280 characters max) using the logged-in browser session. Always requires explicit human publish approval before clicking Post, regardless of bot mode.
---

# Post to X

## Inputs
- text (required): post copy (truncated to 280 characters)

## Steps
1. Open `https://x.com/home` and focus the `Post text` composer textbox.
2. Enter `text` (bounded to 280 characters).
3. Pause at the `confirm` approval step with the exact preview and wait for explicit human `publish` approval (mandatory in `ask`, `auto`, and `full` mode).
4. After approval is granted, click `Post` once (no retry) and wait for `Your post was sent`.

## How to check
The `Your post was sent` toast is visible and no duplicate submission occurred.

## Return
Confirmation that the post was published on X with the final text.

## If something fails
Report which step failed without retrying the `Post` click automatically.
