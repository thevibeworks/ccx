package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
)

// Codex 0.147 made item_completed TurnItems the persisted, UI-facing
// transcript. Raw response_item messages are model I/O and can contain injected
// developer/user envelopes, so they are not a safe conversation source.
//
// CompletedTurnMessage is one such visible message. Exported so every
// surface that reads rollouts line by line (sessionlog) applies the
// same source-selection rule as the parser (docs/design/0004).
type CompletedTurnMessage struct {
	ID   string
	Role string
	Text string
	// Thinking is the reasoning summary the message opened with; Text is
	// what the agent said after it, often nothing (SplitThinking).
	Thinking string
}

type itemCompletedPayload struct {
	Type string          `json:"type"`
	Item json.RawMessage `json:"item"`
}

type turnItemMessagePayload struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Content []turnItemContent `json:"content"`
}

type turnItemContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

func hasCompletedTurnMessages(filePath string) (bool, error) {
	file, err := openThread(filePath)
	if err != nil {
		return false, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBufferBytes)
	for scanner.Scan() {
		if !bytes.Contains(scanner.Bytes(), []byte("item_completed")) {
			continue // cheaper than decoding every line of an older rollout
		}
		var rollout rolloutLine
		if err := json.Unmarshal(scanner.Bytes(), &rollout); err != nil || rollout.Type != "event_msg" {
			continue
		}
		if _, ok := DecodeCompletedTurnMessage(rollout.Payload); ok {
			return true, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	return false, nil
}

// DecodeCompletedTurnMessage returns the visible message carried by an
// event_msg payload when it is an item_completed UserMessage or
// AgentMessage; ok is false for every other payload.
func DecodeCompletedTurnMessage(raw json.RawMessage) (CompletedTurnMessage, bool) {
	var completed itemCompletedPayload
	if err := json.Unmarshal(raw, &completed); err != nil || completed.Type != "item_completed" {
		return CompletedTurnMessage{}, false
	}

	var item turnItemMessagePayload
	if err := json.Unmarshal(completed.Item, &item); err != nil {
		return CompletedTurnMessage{}, false
	}

	role := ""
	switch item.Type {
	case "UserMessage":
		role = "user"
	case "AgentMessage":
		role = "assistant"
	default:
		return CompletedTurnMessage{}, false
	}

	parts := make([]string, 0, len(item.Content))
	hasAttachment := false
	for _, content := range item.Content {
		switch strings.ToLower(content.Type) {
		case "text":
			if text := strings.TrimSpace(content.Text); text != "" {
				parts = append(parts, text)
			}
		case "image", "local_image":
			hasAttachment = true
		case "audio", "local_audio":
			hasAttachment = true
		case "skill", "mention":
			if name := strings.TrimSpace(content.Name); name != "" {
				parts = append(parts, "["+name+"]")
			}
		}
	}

	text := strings.Join(parts, "\n")
	if text == "" && hasAttachment {
		text = imageOnlyMessagePlaceholder
	}
	message := CompletedTurnMessage{ID: item.ID, Role: role, Text: text}
	if role == "assistant" {
		message.Thinking, message.Text = SplitThinking(text)
	}
	return message, true
}

// SplitThinking takes the reasoning summary off the front of an agent
// message. Codex 0.144 and 0.145 could write one as if it were said:
// <thinking>**A****B**</thinking>, its headings run together. The tag
// may be left open; then only a heading right after it tells it from an
// answer that talks about the tag.
func SplitThinking(message string) (thinking, said string) {
	const open, shut = "<thinking>", "</thinking>"
	said = strings.TrimSpace(message)
	var parts []string
	for strings.HasPrefix(said, open) {
		body, rest, closed := strings.Cut(said[len(open):], shut)
		if !closed && !strings.HasPrefix(body, "**") {
			break
		}
		if body = strings.TrimSpace(strings.ReplaceAll(body, "****", "**\n\n**")); body != "" {
			parts = append(parts, body)
		}
		said = strings.TrimSpace(rest)
	}
	if len(parts) == 0 && said != "" {
		return "", said
	}
	return strings.Join(parts, "\n\n"), said
}
