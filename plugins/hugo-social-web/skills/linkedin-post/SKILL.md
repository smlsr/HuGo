---
name: linkedin-post
description: Compose and publish a post on LinkedIn using the logged-in browser session. Always requires explicit human publish approval before clicking Post, regardless of bot mode.
---

# Post to LinkedIn

## Inputs
- text (required): the body of the post (up to 3000 characters)
- image_path (optional): local path to an image attachment

## Steps
1. Open `https://www.linkedin.com/feed/` and click the `Start a post` button to open the post composer dialog.
2. Focus the post editor textbox and enter `text`.
3. If `image_path` is provided, attach the image using `Add media`.
4. Pause at the `confirm` approval step with the exact post preview and wait for explicit human `publish` approval (mandatory in `ask`, `auto`, and `full` mode).
5. Only after approval is granted, click `Post` once (no retry) and wait for the `Post successful` confirmation.

## How to check
The post confirmation banner appears on the feed and no duplicate submission was attempted.

## Return
Confirmation that the post was published along with a short summary of the posted text.

## If something fails
Report which step failed and whether the composer is still open; never retry clicking `Post` automatically.
