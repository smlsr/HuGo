# Clients
Read @docs/spec/FRONTEND.md and @docs/spec/SCREENS.md. Flutter features import only `data`, `hugo_ui`, `hugo_chat`. Web routes use the client from context. Generated clients only.


# UI clicks
Every clickable (button, link, row, toggle, menu item) has the test id from `docs/spec/SCREENS.md` and a user-event test asserting the visible result. Five states per screen: loading, empty, error, ready, offline. Hide or disable what `getMyPermissions` does not allow. Status always has a text label.
