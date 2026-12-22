package main

import (
	"bytes"
	"context"
	"os/exec"
	"time"

	"go.mau.fi/whatsmeow"
	waE2E "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func mentionVoiceTable() {
	if CRMDB != nil {
		CRMDB.Exec("CREATE TABLE IF NOT EXISTS mention_voice (bot_jid TEXT PRIMARY KEY, data BYTEA, seconds INT)")
	}
}

// .setmentionvoice — voice note ko reply karke ye command likho
func handleSetMentionVoice(client *whatsmeow.Client, v *events.Message) {
	var aud *waE2E.AudioMessage
	if a := v.Message.GetAudioMessage(); a != nil {
		aud = a
	} else if ci := v.Message.GetExtendedTextMessage().GetContextInfo(); ci != nil {
		if q := ci.GetQuotedMessage(); q != nil {
			aud = q.GetAudioMessage()
		}
	}
	if aud == nil {
		replyMessage(client, v, "🎙️ Pehle apni voice note bhejo, phir usay reply karke *.setmentionvoice* likho.")
		return
	}
	data, err := client.Download(context.Background(), aud)
	if err != nil || len(data) == 0 {
		replyMessage(client, v, "❌ Voice download nahi hui, dobara try karo.")
		return
	}
	mentionVoiceTable()
	if CRMDB == nil {
		replyMessage(client, v, "❌ Database connected nahi hai.")
		return
	}
	botJID := client.Store.ID.User
	_, err = CRMDB.Exec("INSERT INTO mention_voice (bot_jid, data, seconds) VALUES ($1,$2,$3) ON CONFLICT (bot_jid) DO UPDATE SET data=$2, seconds=$3",
		botJID, data, int(aud.GetSeconds()))
	if err != nil {
		replyMessage(client, v, "❌ Voice save nahi hui: "+err.Error())
		return
	}
	replyMessage(client, v, "✅ Mention voice set ho gayi! Ab group mein koi tumhein mention karega to reply mein ye voice jayegi.")
}

func getMentionedJIDs(v *events.Message) []string {
	var ci *waE2E.ContextInfo
	switch {
	case v.Message.GetExtendedTextMessage() != nil:
		ci = v.Message.GetExtendedTextMessage().GetContextInfo()
	case v.Message.GetImageMessage() != nil:
		ci = v.Message.GetImageMessage().GetContextInfo()
	case v.Message.GetVideoMessage() != nil:
		ci = v.Message.GetVideoMessage().GetContextInfo()
	case v.Message.GetAudioMessage() != nil:
		ci = v.Message.GetAudioMessage().GetContextInfo()
	}
	if ci == nil {
		return nil
	}
	return ci.GetMentionedJID()
}

// Group mein mention ho to reply mein set ki hui voice bhejo
func checkMentionVoice(client *whatsmeow.Client, v *events.Message) {
	if !v.Info.IsGroup || v.Info.IsFromMe || client.Store == nil || client.Store.ID == nil {
		return
	}
	mentioned := false
	for _, j := range getMentionedJIDs(v) {
		// Mention phone number (@s.whatsapp.net) ya hidden ID (@lid) dono mein aa sakta hai.
		// LID ho to pehle asli number mein badlo, warna match kabhi nahi hoga.
		parsed, err := types.ParseJID(j)
		if err != nil {
			continue
		}
		resolved := resolveLIDToPN(client, parsed.ToNonAD())
		if resolved.User == client.Store.ID.ToNonAD().User {
			mentioned = true
			break
		}
	}
	if !mentioned || CRMDB == nil {
		return
	}
	mentionVoiceTable()
	var data []byte
	var seconds int
	err := CRMDB.QueryRow("SELECT data, seconds FROM mention_voice WHERE bot_jid=$1", client.Store.ID.User).Scan(&data, &seconds)
	if err != nil || len(data) == 0 {
		return
	}
	converted := convertToOpus(data)
	if len(converted) > 0 {
		data = converted
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	up, err := client.Upload(ctx, data, whatsmeow.MediaAudio)
	if err != nil {
		return
	}
	if seconds <= 0 {
		seconds = 5
	}
	msg := &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
		URL:           proto.String(up.URL),
		DirectPath:    proto.String(up.DirectPath),
		MediaKey:      up.MediaKey,
		Mimetype:      proto.String("audio/ogg; codecs=opus"),
		FileEncSHA256: up.FileEncSHA256,
		FileSHA256:    up.FileSHA256,
		FileLength:    proto.Uint64(uint64(len(data))),
		Seconds:       proto.Uint32(uint32(seconds)),
		PTT:           proto.Bool(true),
		ContextInfo: &waE2E.ContextInfo{
			StanzaID:      proto.String(v.Info.ID),
			Participant:   proto.String(v.Info.Sender.String()),
			QuotedMessage: v.Message,
		},
	}}
	client.SendMessage(ctx, v.Info.Chat, msg)
	_ = types.MessageID("")
}

func convertToOpus(data []byte) []byte {
	cmd := exec.Command("ffmpeg", "-y", "-i", "pipe:0", "-c:a", "libopus", "-b:a", "32k", "-ac", "1", "-ar", "24000", "-f", "ogg", "pipe:1")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return out
}
