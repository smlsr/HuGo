---
name: facebook-page-post
description: Compose and publish a post to a Facebook Page using the logged-in browser session. Always requires explicit human publish approval before clicking Post, regardless of bot mode.
---

# Publish a Facebook Page Post

## Inputs
- page_name (required): name of the Facebook Page to publish to
- text (required): post copy (up to 5000 characters)

## Steps
1. Open `https://www.facebook.com/pages/` and click `Create post` to open the Page composer dialog.
2. Enter `text` in the composer textbox.
3. Pause at the `confirm` approval step with the page name and post preview and wait for explicit human `publish` approval (mandatory in `ask`, `auto`, and `full` mode).
4. After approval is granted, click `Post` once (no retry) and wait for the `Post published` confirmation.

## How to check
The confirmation banner `Post published` appears and no duplicate click occurred.

## Return
Confirmation that the Facebook Page post was published along with the target page name.

## If something fails
Report which step failed without retrying the `Post` click automatically.
