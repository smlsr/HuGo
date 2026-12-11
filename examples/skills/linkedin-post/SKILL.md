---
name: linkedin-post
description: Publish a text post, optionally with one image, to the signed-in LinkedIn account. Use when the user asks to post, share or announce something on LinkedIn.
---

# Post to LinkedIn

## Inputs
- text (required): the post body, up to 3,000 characters
- image_path (optional): a file in the workspace

## Steps
1. Open https://www.linkedin.com/feed/. If a sign-in page appears, call `request_sign_in` for linkedin.com and wait.
2. Take a snapshot. Click the button named "Start a post".
3. Type the text into the post editor.
4. If image_path is set, click "Add media" and upload the file.
5. Stop and ask for approval, showing the final text and image. Posting is a publish action.
6. After approval, click "Post".

## How to check
A toast "Post successful" appears or the new post is first in the feed.

## Return
The post URL.

## If something fails
Snapshot again and look for the closest match by role and purpose. If still missing, stop and say what you saw. Never retry after clicking "Post".
