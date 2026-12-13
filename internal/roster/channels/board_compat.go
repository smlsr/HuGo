package channels

import "strings"

// ChannelKindRoom is the legacy synchronous multi-bot room kind (subject to the 2..6 bot cap).
const ChannelKindRoom = "room"

// ChannelKindBoard is the CAP-BOT-ROOMS async message board kind (unlimited bot membership;
// governed by D-087/D-090 activity guards rather than the legacy 2..6 room cap).
const ChannelKindBoard = "board"

// IsBoardChannel reports whether a `channels.kind` value denotes an async message board
// exempt from legacy synchronous room 2..6 bot-count limits.
func IsBoardChannel(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), ChannelKindBoard)
}
