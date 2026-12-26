package main

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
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
		CRMDB.Exec("CREATE TABLE IF NOT EXISTS mention_voice_all (bot_jid TEXT PRIMARY KEY, data BYTEA, seconds INT)")
	}
}

// .setmentionvoice = sirf mujhe mention kare to ye voice
// .setallvoice = sab ko @all/tagall kare to alag voice
func handleSetMentionVoice(client *whatsmeow.Client, v *events.Message) {
	handleSetVoiceKind(client, v, false)
}
func handleSetAllVoice(client *whatsmeow.Client, v *events.Message) {
	handleSetVoiceKind(client, v, true)
}
func handleSetVoiceKind(client *whatsmeow.Client, v *events.Message, all bool) {
	var aud *waE2E.AudioMessage
	if a := v.Message.GetAudioMessage(); a != nil {
		aud = a
	} else if ci := v.Message.GetExtendedTextMessage().GetContextInfo(); ci != nil {
		if q := ci.GetQuotedMessage(); q != nil {
			aud = q.GetAudioMessage()
		}
	}
	if aud == nil {
		cmdName := ".setmentionvoice"
		if all {
			cmdName = ".setallvoice"
		}
		replyMessage(client, v, "🎙️ Pehle apni voice note bhejo, phir usay reply karke *"+cmdName+"* likho.")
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
	table := "mention_voice"
	if all {
		table = "mention_voice_all"
	}
	_, err = CRMDB.Exec("INSERT INTO "+table+" (bot_jid, data, seconds) VALUES ($1,$2,$3) ON CONFLICT (bot_jid) DO UPDATE SET data=$2, seconds=$3",
		botJID, data, int(aud.GetSeconds()))
	if err != nil {
		replyMessage(client, v, "❌ Voice save nahi hui: "+err.Error())
		return
	}
	if all {
		replyMessage(client, v, "✅ *All-mention voice set ho gayi!* Ab group mein koi sab ko @all/tagall karega to reply mein YE voice jayegi. Sirf tumhein mention kare to .setmentionvoice wali alag voice jayegi.")
	} else {
		replyMessage(client, v, "✅ *Mention voice set ho gayi!* Ab group mein koi sirf tumhein mention karega to reply mein YE voice jayegi. Sab ko @all kare to .setallvoice wali alag voice jayegi.")
	}
}

func getContextInfo(v *events.Message) *waE2E.ContextInfo {
	switch {
	case v.Message.GetExtendedTextMessage() != nil:
		return v.Message.GetExtendedTextMessage().GetContextInfo()
	case v.Message.GetImageMessage() != nil:
		return v.Message.GetImageMessage().GetContextInfo()
	case v.Message.GetVideoMessage() != nil:
		return v.Message.GetVideoMessage().GetContextInfo()
	case v.Message.GetAudioMessage() != nil:
		return v.Message.GetAudioMessage().GetContextInfo()
	case v.Message.GetDocumentMessage() != nil:
		return v.Message.GetDocumentMessage().GetContextInfo()
	}
	return nil
}

func getMentionedJIDs(v *events.Message) []string {
	ci := getContextInfo(v)
	if ci == nil {
		return nil
	}
	return ci.GetMentionedJID()
}

func mentionMessageText(v *events.Message) string {
	switch {
	case v.Message.GetConversation() != "":
		return v.Message.GetConversation()
	case v.Message.GetExtendedTextMessage() != nil:
		return v.Message.GetExtendedTextMessage().GetText()
	case v.Message.GetImageMessage() != nil:
		return v.Message.GetImageMessage().GetCaption()
	case v.Message.GetVideoMessage() != nil:
		return v.Message.GetVideoMessage().GetCaption()
	case v.Message.GetDocumentMessage() != nil:
		return v.Message.GetDocumentMessage().GetCaption()
	}
	return ""
}

// WhatsApp ka asli @all mention mentionedJID mein nahi aata — wo
// contextInfo.nonJidMentions = 1 mein aata hai. Purani whatsmeow proto mein
// ye field ho ya na ho, is liye reflection se parho taake build na toote.
func nonJidMentionsValue(ci *waE2E.ContextInfo) uint64 {
	if ci == nil {
		return 0
	}
	m := ci.ProtoReflect()
	fd := m.Descriptor().Fields().ByName("nonJidMentions")
	if fd == nil || !m.Has(fd) {
		return 0
	}
	switch fd.Kind().String() {
	case "enum":
		return uint64(m.Get(fd).Enum())
	case "int32", "int64", "sint32", "sint64", "sfixed32", "sfixed64":
		if n := m.Get(fd).Int(); n > 0 {
			return uint64(n)
		}
		return 0
	default:
		return m.Get(fd).Uint()
	}
}

func textHasAllTag(text string) bool {
	lower := strings.ToLower(text)
	for _, tag := range []string{"@all", "@everyone"} {
		for i := 0; ; {
			idx := strings.Index(lower[i:], tag)
			if idx < 0 {
				break
			}
			end := i + idx + len(tag)
			// "@all" ke foran baad letter ho to wo koi aur lafz hai, tag nahi.
			if end >= len(lower) || lower[end] < 'a' || lower[end] > 'z' {
				return true
			}
			i = end
		}
	}
	return false
}

// Koi sab ko tag kare to bhi voice jani chahiye. Teen tareeqe pakdo:
// 1) WhatsApp asli @all (nonJidMentions), 2) text mein @all/@everyone,
// 3) kisi bot ka tagall/hidetag — mentionedJID mein taqreeban saare members.
func isAllTag(client *whatsmeow.Client, v *events.Message, mentioned []string) bool {
	if nonJidMentionsValue(getContextInfo(v)) != 0 {
		return true
	}
	if textHasAllTag(mentionMessageText(v)) {
		return true
	}
	if len(mentioned) < 3 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := client.GetGroupInfo(ctx, v.Info.Chat)
	if err != nil || info == nil || len(info.Participants) == 0 {
		// Group info na mile to bohat lambi mention list ko hi tagall samjho.
		return len(mentioned) >= 20
	}
	// Sender khud ko tag nahi karta, is liye participants-1 tak ja sakta hai.
	return len(mentioned) >= len(info.Participants)-1 ||
		len(mentioned)*100 >= len(info.Participants)*80
}

// Group mein mention ho to reply mein set ki hui voice bhejo
func checkMentionVoice(client *whatsmeow.Client, v *events.Message) {
	if !v.Info.IsGroup || v.Info.IsFromMe || client.Store == nil || client.Store.ID == nil {
		return
	}
	mentionedJIDs := getMentionedJIDs(v)
	mentioned := false
	for _, j := range mentionedJIDs {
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
	// Sirf apna mention nahi — koi group mein sab ko tag (@all / tagall /
	// hidetag) kare tab bhi wahi voice reply jayegi.
	// @all/tagall mein tum bhi mention hote ho, is liye pehle all check karo:
	// all ho to all-wali voice, sirf tum mention ho to mention-wali voice.
	allTag := isAllTag(client, v, mentionedJIDs)
	if (!mentioned && !allTag) || CRMDB == nil {
		return
	}
	fmt.Printf("[MENTION-VOICE] trigger mention=%v allTag=%v group=%s sender=%s mentions=%d nonJid=%d\n",
		mentioned, allTag, v.Info.Chat.String(), v.Info.Sender.String(),
		len(mentionedJIDs), nonJidMentionsValue(getContextInfo(v)))
	mentionVoiceTable()
	var data []byte
	var seconds int
	table, fallback := "mention_voice", "mention_voice_all"
	if allTag {
		table, fallback = "mention_voice_all", "mention_voice"
	}
	err := CRMDB.QueryRow("SELECT data, seconds FROM "+table+" WHERE bot_jid=$1", client.Store.ID.User).Scan(&data, &seconds)
	if err != nil || len(data) == 0 {
		// Alag voice set nahi ki to dusri wali hi bhej do, khamoshi na ho
		err = CRMDB.QueryRow("SELECT data, seconds FROM "+fallback+" WHERE bot_jid=$1", client.Store.ID.User).Scan(&data, &seconds)
		if err != nil || len(data) == 0 {
			fmt.Printf("[MENTION-VOICE] voice set nahi hai allTag=%v\n", allTag)
			return
		}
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
