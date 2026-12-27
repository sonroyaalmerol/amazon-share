package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	memoryRows  = 200
	memoryDays  = 90
	recallNotes = 10
	aiNotice    = "By the way, AI reads your messages to me, so please leave out private details like passwords. If you don't want that, tell me to turn the AI off."
	chatIsOff   = "Okay, chat is off and I've forgotten our earlier chats. You can still send me Amazon links. To turn it back on, reply CHAT ON."
)

// remember saves a note the model can look up after its context is cleared.
// Never pass addresses, cards, codes or personalization text.
func (c *conversation) remember(ctx context.Context, format string, args ...any) {
	if c.db == nil || c.agent == nil || c.chatOff {
		return
	}
	member := trackingMember(c.sender, c.token)
	note := strings.Join(strings.Fields(fmt.Sprintf(format, args...)), " ")
	_, err := c.db.ExecContext(ctx, "INSERT INTO memories (member, created, note) VALUES (?, ?, ?)", member, time.Now().Unix(), note)
	if err == nil {
		_, err = c.db.ExecContext(ctx, `DELETE FROM memories WHERE member = ? AND (created < ? OR id NOT IN
			(SELECT id FROM memories WHERE member = ? ORDER BY id DESC LIMIT ?))`,
			member, time.Now().AddDate(0, 0, -memoryDays).Unix(), member, memoryRows)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not save chat memory.")
	}
}

func searchWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// recall finds the notes sharing the most words with a search, or the latest
// ones when nothing fits.
func (c *conversation) recall(ctx context.Context, search string) string {
	const nothing = "Nothing found."
	if c.db == nil || c.chatOff {
		return nothing
	}
	rows, err := c.db.QueryContext(ctx, "SELECT created, note FROM memories WHERE member = ? AND created >= ? ORDER BY id DESC LIMIT ?",
		trackingMember(c.sender, c.token), time.Now().AddDate(0, 0, -memoryDays).Unix(), memoryRows)
	if err != nil {
		return nothing
	}
	defer rows.Close()
	type note struct {
		text        string
		score, rank int
	}
	var notes []note
	wanted := searchWords(search)
	for rows.Next() {
		var created int64
		var text string
		if rows.Scan(&created, &text) != nil {
			return nothing
		}
		n := note{text: time.Unix(created, 0).Format("Jan 2 15:04") + " " + text, rank: len(notes)}
		have := searchWords(text)
		for _, word := range wanted {
			if slices.Contains(have, word) {
				n.score++
			}
		}
		notes = append(notes, n)
	}
	if rows.Err() != nil || len(notes) == 0 {
		return nothing
	}
	slices.SortStableFunc(notes, func(a, b note) int { return b.score - a.score })
	if notes[0].score > 0 {
		notes = slices.DeleteFunc(notes, func(n note) bool { return n.score == 0 })
	}
	notes = notes[:min(recallNotes, len(notes))]
	slices.SortFunc(notes, func(a, b note) int { return a.rank - b.rank })
	var lines []string
	for _, n := range notes {
		lines = append(lines, "- "+n.text)
	}
	return strings.Join(lines, "\n")
}

func (c *conversation) loadChat(ctx context.Context) error {
	err := c.db.QueryRowContext(ctx, "SELECT off FROM chats WHERE member = ?", trackingMember(c.sender, c.token)).Scan(&c.chatOff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	c.noticed = err == nil
	return err
}

// setChat saves the chat setting. Turning chat off also deletes its memory.
func (c *conversation) setChat(ctx context.Context, off bool) bool {
	c.chatOff, c.noticed = off, true
	if off {
		c.chatSession = ""
		c.history = history{}
	}
	if c.db == nil {
		return true
	}
	member := trackingMember(c.sender, c.token)
	_, err := c.db.ExecContext(ctx, "INSERT OR REPLACE INTO chats VALUES (?, ?)", member, off)
	if err == nil && off {
		_, err = c.db.ExecContext(ctx, "DELETE FROM memories WHERE member = ?", member)
	}
	return err == nil
}
