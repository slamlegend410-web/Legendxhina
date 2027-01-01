package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ==========================================
// 📂 GROUP DATABASE INITIALIZATION
// ==========================================
func initGroupDB() {
	createTableQuery := `
	CREATE TABLE IF NOT EXISTS group_settings (
		group_jid TEXT PRIMARY KEY,
		antilink BOOLEAN DEFAULT 0,
		antipic BOOLEAN DEFAULT 0,
		antivideo BOOLEAN DEFAULT 0,
		antisticker BOOLEAN DEFAULT 0,
		welcome BOOLEAN DEFAULT 0,
		antidelete BOOLEAN DEFAULT 0
	);`
	settingsDB.Exec(createTableQuery) 
}

// وارننگز کا ریکارڈ رکھنے کے لیے میموری اور تھریڈ سیفٹی لاک
// وارننگز کا ریکارڈ رکھنے کے لیے میموری اور تھریڈ سیفٹی لاک
// وارننگز کا ریکارڈ رکھنے کے لیے میموری اور لاک
var linkWarnings = make(map[string]int)
var warningMutex sync.Mutex

func checkAntiLink(client *whatsmeow.Client, v *events.Message, body string) bool {
	if !v.Info.IsGroup || v.Info.IsFromMe || isGroupAdmin(client, v) { return false }

	if strings.Contains(body, "http://") || strings.Contains(body, "https://") || 
	   strings.Contains(body, "wa.me/") || strings.Contains(body, "chat.whatsapp.com/") {
		   
		var isAntiLinkOn bool
		settingsDB.QueryRow("SELECT antilink FROM group_settings WHERE group_jid = ?", v.Info.Chat.User).Scan(&isAntiLinkOn)
		
		if isAntiLinkOn {
			// 🚀 ڈائریکٹ ایکشن (Delete)
			revokeMsg := client.BuildRevoke(v.Info.Chat, v.Info.Sender, v.Info.ID)
			_, err := client.SendMessage(context.Background(), v.Info.Chat, revokeMsg)
			if err != nil { return false }

			// یوزر ڈیٹا
			senderJID := v.Info.Sender.ToNonAD().String()
			senderNum := v.Info.Sender.ToNonAD().User
			userKey := v.Info.Chat.User + "|" + senderNum
			
			warningMutex.Lock()
			linkWarnings[userKey]++
			strikes := linkWarnings[userKey]
			warningMutex.Unlock()

			if strikes == 1 {
				// ⚠️ First Strike: Warning with proper Mention
				warnText := fmt.Sprintf("🚫 *𝗔𝗡𝗧𝗜-𝗟𝗜𝗡𝗞 𝗦𝗬𝗦𝗧𝗘𝗠*\n\n⚠️ @%s, this is your first and last warning!\nSharing links is strictly prohibited. You will be kicked next time.", senderNum)
				replyMessages(client, v, warnText, []string{senderJID})
			} else {
				// 🚨 Second Strike: Kick
				_, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{v.Info.Sender.ToNonAD()}, whatsmeow.ParticipantChangeRemove)
				if err == nil {
					kickText := fmt.Sprintf("🚫 *𝗔𝗡𝗧𝗜-𝗟𝗜𝗡𝗞 𝗦𝗬𝗦𝗧𝗘𝗠*\n\n🚨 @%s has been removed for violating rules!", senderNum)
					replyMessages(client, v, kickText, []string{senderJID})
				}
				
				warningMutex.Lock()
				delete(linkWarnings, userKey)
				warningMutex.Unlock()
			}
			return true 
		}
	}
	return false
}



// ⚙️ Group Settings Toggle
func handleGroupToggle(client *whatsmeow.Client, v *events.Message, settingName string, dbColumn string, args string) {
	args = strings.ToLower(strings.TrimSpace(args))
	if args != "on" && args != "off" {
		replyMessage(client, v, fmt.Sprintf("❌ Invalid usage! Use: `.%s on` or `.%s off`", dbColumn, dbColumn))
		return
	}

	state := false
	if args == "on" { state = true }

	if _, err := settingsDB.Exec("INSERT OR IGNORE INTO group_settings (group_jid) VALUES (?)", v.Info.Chat.User); err != nil {
		replyMessage(client, v, "❌ Database error: "+err.Error())
		return
	}
	query := fmt.Sprintf("UPDATE group_settings SET %s = ? WHERE group_jid = ?", dbColumn)
	if _, err := settingsDB.Exec(query, state, v.Info.Chat.User); err != nil {
		replyMessage(client, v, "❌ Database error: "+err.Error())
		return
	}
	
	react(client, v, "✅")
	replyMessage(client, v, fmt.Sprintf("✅ *%s* is now turned *%s* for this group.", settingName, strings.ToUpper(args)))
}

// ==========================================
// 🛡️ DIRECT ACTION COMMANDS 
// ==========================================

// 🎯 ہدف والا یوزر نکالنے کا ہیلپر
func getTargetJID(v *events.Message, args string) (types.JID, bool) {
	extMsg := v.Message.GetExtendedTextMessage()
	if extMsg != nil && extMsg.ContextInfo != nil && extMsg.ContextInfo.Participant != nil {
		target, _ := types.ParseJID(*extMsg.ContextInfo.Participant)
		return target, true
	}
	
	if extMsg != nil && extMsg.ContextInfo != nil && len(extMsg.ContextInfo.MentionedJID) > 0 {
		target, _ := types.ParseJID(extMsg.ContextInfo.MentionedJID[0])
		return target, true
	}

	if args != "" {
		phone := cleanPhoneNumber(args)
		target := types.NewJID(phone, types.DefaultUserServer)
		return target, true
	}

	return types.EmptyJID, false
}

// 🧹 کلین فون نمبر
func cleanPhoneNumber(phone string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' { return r }
		return -1
	}, phone)
	return cleaned
}

// 🚫 Kick
func handleKick(client *whatsmeow.Client, v *events.Message, args string) {
	targetJID, ok := getTargetJID(v, args)
	if !ok {
		replyMessage(client, v, "❌ Please reply to a message, tag someone, or provide a number to kick.")
		return
	}

	_, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{targetJID}, whatsmeow.ParticipantChangeRemove)
	if err != nil {
		replyMessage(client, v, "❌ Action Failed! I am probably not an Admin.")
		return
	}
	react(client, v, "✅")
}

// ➕ Add (With Privacy Check Fix)
func handleAdd(client *whatsmeow.Client, v *events.Message, args string) {
	if args == "" {
		replyMessage(client, v, "❌ Please provide a phone number to add.\nExample: `.add 923001234567`")
		return
	}

	targetJID := types.NewJID(cleanPhoneNumber(args), types.DefaultUserServer)
	
	resp, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{targetJID}, whatsmeow.ParticipantChangeAdd)
	if err != nil {
		replyMessage(client, v, "❌ Action Failed! I am probably not an Admin.")
		return
	}

	// 🛠️ FIX: Status کی جگہ Error یوز کیا گیا ہے
	for _, change := range resp {
		if change.JID.User == targetJID.User {
			if change.Error == 403 {
				replyMessage(client, v, "❌ Failed! The user has strict Privacy Settings. They cannot be added directly.")
				return
			}
		}
	}
	
	react(client, v, "✅")
	replyMessage(client, v, "✅ User added successfully!")
}

// 🔼 Promote
func handlePromote(client *whatsmeow.Client, v *events.Message, args string) {
	targetJID, ok := getTargetJID(v, args)
	if !ok { replyMessage(client, v, "❌ Target not found."); return }

	_, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{targetJID}, whatsmeow.ParticipantChangePromote)
	if err != nil { 
		replyMessage(client, v, "❌ Action Failed! I am probably not an Admin.") 
	} else { 
		react(client, v, "✅") // 🛠️ FIX: React Arguments
	}
}

// 🔽 Demote
func handleDemote(client *whatsmeow.Client, v *events.Message, args string) {
	targetJID, ok := getTargetJID(v, args)
	if !ok { replyMessage(client, v, "❌ Target not found."); return }

	_, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{targetJID}, whatsmeow.ParticipantChangeDemote)
	if err != nil { 
		replyMessage(client, v, "❌ Action Failed! I am probably not an Admin.") 
	} else { 
		react(client, v, "✅") // 🛠️ FIX: React Arguments
	}
}

// 🔓 Group Open/Close
func handleGroupState(client *whatsmeow.Client, v *events.Message, state string) {
	state = strings.ToLower(strings.TrimSpace(state))
	isClosed := false
	if state == "close" { isClosed = true } else if state != "open" {
		replyMessage(client, v, "❌ Invalid usage! Use `.group open` or `.group close`")
		return
	}
	
	err := client.SetGroupAnnounce(context.Background(), v.Info.Chat, isClosed)
	if err != nil { 
		replyMessage(client, v, "❌ Action Failed! I am probably not an Admin.") 
	} else { 
		react(client, v, "✅") // 🛠️ FIX: React Arguments
	}
}

// 🗑️ Delete Message
func handleDel(client *whatsmeow.Client, v *events.Message) {
	extMsg := v.Message.GetExtendedTextMessage()
	if extMsg == nil || extMsg.ContextInfo == nil || extMsg.ContextInfo.StanzaID == nil {
		replyMessage(client, v, "❌ Please reply to a message to delete it!")
		return
	}

	targetID := *extMsg.ContextInfo.StanzaID

	// 🛠️ FIX: RevokeMessage arguments updated
	_, err := client.RevokeMessage(context.Background(), v.Info.Chat, types.MessageID(targetID))
	if err != nil {
		replyMessage(client, v, "❌ Failed to delete. I might not be an Admin, or the message is too old.")
	}
}

// 📢 Tag All & Ghost Tag
func handleTags(client *whatsmeow.Client, v *events.Message, isHidden bool, args string) {
	groupInfo, err := client.GetGroupInfo(context.Background(), v.Info.Chat)
	if err != nil { return }

	var mentions []string
	var textBuilder strings.Builder

	if !isHidden {
		textBuilder.WriteString("📢 *TAGGING EVERYONE*\n\n")
		if args != "" { textBuilder.WriteString(fmt.Sprintf("💬 *Message:* %s\n\n", args)) }
	} else {
		textBuilder.WriteString(args)
	}

	for _, p := range groupInfo.Participants {
		mentions = append(mentions, p.JID.String())
		if !isHidden { textBuilder.WriteString(fmt.Sprintf("❖ @%s\n", p.JID.User)) }
	}

	client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
		ExtendedTextMessage: &waProto.ExtendedTextMessage{
			Text: proto.String(textBuilder.String()),
			ContextInfo: &waProto.ContextInfo{
				MentionedJID: mentions,
			},
		},
	})
}

// ==========================================
// 🚀 .vv COMMAND (Silent Media Extractor)
// ==========================================
func unwrapMediaMessage(m *waProto.Message) *waProto.Message {
	for m != nil {
		switch {
		case m.GetViewOnceMessage() != nil:
			m = m.GetViewOnceMessage().GetMessage()
		case m.GetViewOnceMessageV2() != nil:
			m = m.GetViewOnceMessageV2().GetMessage()
		case m.GetViewOnceMessageV2Extension() != nil:
			m = m.GetViewOnceMessageV2Extension().GetMessage()
		case m.GetEphemeralMessage() != nil:
			m = m.GetEphemeralMessage().GetMessage()
		case m.GetDocumentWithCaptionMessage() != nil:
			m = m.GetDocumentWithCaptionMessage().GetMessage()
		case m.GetDeviceSentMessage() != nil:
			m = m.GetDeviceSentMessage().GetMessage()
		default:
			return m
		}
	}
	return m
}

// Saved media owner ke apne DM mein bhejo (auto view-once forward)
func sendSavedMediaToSelf(client *whatsmeow.Client, msgID, caption string) {
	if CRMDB == nil || client.Store.ID == nil {
		return
	}
	var data []byte
	var kind string
	row := CRMDB.QueryRow("SELECT data, media_type FROM crm_media WHERE msg_id = $1", msgID)
	if err := row.Scan(&data, &kind); err != nil || len(data) == 0 {
		fmt.Printf("⚠️ [AUTO VV] Saved media nahi mila: %v\n", err)
		return
	}
	var msg waProto.Message
	switch kind {
	case "video":
		up, err := client.Upload(context.Background(), data, whatsmeow.MediaVideo)
		if err != nil { fmt.Printf("⚠️ [AUTO VV] Upload failed: %v\n", err); return }
		msg.VideoMessage = &waProto.VideoMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("video/mp4"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String(caption),
		}
	case "audio":
		up, err := client.Upload(context.Background(), data, whatsmeow.MediaAudio)
		if err != nil { fmt.Printf("⚠️ [AUTO VV] Upload failed: %v\n", err); return }
		msg.AudioMessage = &waProto.AudioMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("audio/ogg; codecs=opus"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))), PTT: proto.Bool(true),
		}
	default:
		up, err := client.Upload(context.Background(), data, whatsmeow.MediaImage)
		if err != nil { fmt.Printf("⚠️ [AUTO VV] Upload failed: %v\n", err); return }
		msg.ImageMessage = &waProto.ImageMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("image/jpeg"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String(caption),
		}
	}
	selfJID := client.Store.ID.ToNonAD()
	if _, err := client.SendMessage(context.Background(), selfJID, &msg); err != nil {
		fmt.Printf("⚠️ [AUTO VV] Send failed: %v\n", err)
		return
	}
	fmt.Println("✅ [AUTO VV] View-once owner DM mein bhej diya")
}

func handleVV(client *whatsmeow.Client, v *events.Message) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("⚠️ [VV CRASH PREVENTED]: %v\n", r)
		}
	}()

	botSelf := client.Store.ID.ToNonAD()
	selfJID := types.NewJID(botSelf.User, types.DefaultUserServer)
	notifySelf := func(text string) {
		client.SendMessage(context.Background(), selfJID, &waProto.Message{
			Conversation: proto.String(text),
		})
	}

	extMsg := v.Message.GetExtendedTextMessage()
	if extMsg == nil || extMsg.ContextInfo == nil || extMsg.ContextInfo.QuotedMessage == nil {
		fmt.Println("⚠️ [VV] Quoted message nahi mila — media par reply karke .vv likho")
		if v.Info.IsFromMe {
			notifySelf("⚠️ *.vv* kaam nahi kiya: kisi photo/video par *reply* karke .vv likho.")
		}
		return
	}

	quoted := unwrapMediaMessage(extMsg.ContextInfo.QuotedMessage)
	var data []byte
	var mediaKind string
	var err error

	if img := quoted.GetImageMessage(); img != nil {
		mediaKind = "image"
		data, err = client.Download(context.Background(), img)
	} else if vid := quoted.GetVideoMessage(); vid != nil {
		mediaKind = "video"
		data, err = client.Download(context.Background(), vid)
	} else if aud := quoted.GetAudioMessage(); aud != nil {
		mediaKind = "audio"
		data, err = client.Download(context.Background(), aud)
	} else if doc := quoted.GetDocumentMessage(); doc != nil {
		mediaKind = "document"
		data, err = client.Download(context.Background(), doc)
	}
	if err != nil {
		fmt.Printf("⚠️ [VV] Download failed (%s): %v\n", mediaKind, err)
	}

	// Fallback: quoted media download na ho to database mein saved copy use karo
	if len(data) == 0 && CRMDB != nil && extMsg.ContextInfo.GetStanzaID() != "" {
		// Pehle Postgres mein saved media bytes dekho
		var savedBytes []byte
		var savedKind string
		row := CRMDB.QueryRow("SELECT data, media_type FROM crm_media WHERE msg_id = $1", extMsg.ContextInfo.GetStanzaID())
		if scanErr := row.Scan(&savedBytes, &savedKind); scanErr == nil && len(savedBytes) > 0 {
			data = savedBytes
			if mediaKind == "" {
				mediaKind = savedKind
			}
			fmt.Println("✅ [VV] Media database se mil gaya")
		}
	}
	if len(data) == 0 && CRMDB != nil && extMsg.ContextInfo.GetStanzaID() != "" {
		var mediaURL, savedType string
		row := CRMDB.QueryRow("SELECT media_url, media_type FROM crm_messages WHERE msg_id = $1", extMsg.ContextInfo.GetStanzaID())
		if scanErr := row.Scan(&mediaURL, &savedType); scanErr == nil && mediaURL != "" && !strings.HasPrefix(mediaURL, "db:") {
			if resp, httpErr := http.Get(mediaURL); httpErr == nil {
				defer resp.Body.Close()
				if body, readErr := io.ReadAll(resp.Body); readErr == nil && len(body) > 0 {
					data = body
					if mediaKind == "" {
						mediaKind = savedType
					}
					fmt.Println("✅ [VV] Media database copy se mil gaya")
				}
			}
		}
	}

	// Last fallback: is chat ka sab se recent saved media (1 ghante ke andar)
	if len(data) == 0 && CRMDB != nil {
		chatUser := strings.Split(v.Info.Chat.User, "@")[0]
		var savedBytes []byte
		var savedKind string
		row := CRMDB.QueryRow(`SELECT m.data, m.media_type FROM crm_media m
			JOIN crm_messages c ON c.msg_id = m.msg_id
			WHERE c.chat_jid = $1 AND c.timestamp > $2
			ORDER BY c.timestamp DESC LIMIT 1`, chatUser, v.Info.Timestamp.Unix()-3600)
		if scanErr := row.Scan(&savedBytes, &savedKind); scanErr == nil && len(savedBytes) > 0 {
			data = savedBytes
			if mediaKind == "" {
				mediaKind = savedKind
			}
			fmt.Println("✅ [VV] Media latest media fallback se mil gaya")
		}
	}

	if len(data) == 0 {
		fmt.Printf("⚠️ [VV] Media extract nahi hua (kind=%s)\n", mediaKind)
		if v.Info.IsFromMe {
			notifySelf("⚠️ *.vv* media nahi nikaal saka. Ho sakta hai media expire ho gaya ho — naya view-once aane par dobara try karo.")
		}
		return
	}

	var msg waProto.Message
	switch mediaKind {
	case "video":
		up, upErr := client.Upload(context.Background(), data, whatsmeow.MediaVideo)
		if upErr != nil {
			fmt.Printf("⚠️ [VV] Upload failed: %v\n", upErr)
			return
		}
		msg.VideoMessage = &waProto.VideoMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("video/mp4"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))),
		}
	case "audio":
		up, upErr := client.Upload(context.Background(), data, whatsmeow.MediaAudio)
		if upErr != nil {
			fmt.Printf("⚠️ [VV] Upload failed: %v\n", upErr)
			return
		}
		msg.AudioMessage = &waProto.AudioMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("audio/ogg; codecs=opus"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))), PTT: proto.Bool(true),
		}
	default:
		up, upErr := client.Upload(context.Background(), data, whatsmeow.MediaImage)
		if upErr != nil {
			fmt.Printf("⚠️ [VV] Upload failed: %v\n", upErr)
			return
		}
		msg.ImageMessage = &waProto.ImageMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("image/jpeg"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))),
		}
	}

	cleanSender := strings.Split(v.Info.Chat.User, "@")[0]
	chatType := "👤 Private DM"
	if v.Info.IsGroup {
		chatType = fmt.Sprintf("👥 Group: %s", v.Info.Chat.ToNonAD().User)
	}
	infoText := fmt.Sprintf("🕵️ *VV Extracted!*\n👤 *From:* @%s\n📌 *Chat:* %s\n\n_No one knows_ 🤫", cleanSender, chatType)
	notifySelf(infoText)
	if _, sendErr := client.SendMessage(context.Background(), selfJID, &msg); sendErr != nil {
		fmt.Printf("⚠️ [VV] Send to self failed: %v\n", sendErr)
	} else {
		fmt.Println("✅ [VV] Media apne DM mein bhej diya")
	}
}

// ==========================================
// 👑 GROUP ADMIN CHECKER FUNCTION
// ==========================================
func isGroupAdmin(client *whatsmeow.Client, v *events.Message) bool {
	if !strings.Contains(v.Info.Chat.String(), "@g.us") {
		return false
	}

	groupInfo, err := client.GetGroupInfo(context.Background(), v.Info.Chat)
	if err != nil {
		return false
	}

	candidates := senderCandidateIDs(client, v)

	for _, participant := range groupInfo.Participants {
		if !(participant.IsAdmin || participant.IsSuperAdmin) {
			continue
		}
		pIDs := []string{participant.JID.ToNonAD().User, resolveLIDToPN(client, participant.JID.ToNonAD()).User}
		for _, pid := range pIDs {
			for _, cid := range candidates {
				if pid != "" && pid == cid {
					return true
				}
			}
		}
	}

	return false
}

// antipic / antivideo / antisticker enforcement (pehle sirf toggle tha, check nahi tha)
func checkAntiMedia(client *whatsmeow.Client, v *events.Message) bool {
	if !v.Info.IsGroup || v.Info.IsFromMe || v.Message == nil {
		return false
	}
	col := ""
	switch {
	case v.Message.GetImageMessage() != nil:
		col = "antipic"
	case v.Message.GetVideoMessage() != nil:
		col = "antivideo"
	case v.Message.GetStickerMessage() != nil:
		col = "antisticker"
	default:
		return false
	}
	var on bool
	if err := settingsDB.QueryRow("SELECT COALESCE("+col+",0) FROM group_settings WHERE group_jid = ?", v.Info.Chat.User).Scan(&on); err != nil || !on {
		return false
	}
	if isGroupAdmin(client, v) {
		return false
	}
	revokeMsg := client.BuildRevoke(v.Info.Chat, v.Info.Sender, v.Info.ID)
	if _, err := client.SendMessage(context.Background(), v.Info.Chat, revokeMsg); err != nil {
		return false
	}
	replyMessage(client, v, "🚫 Is group mein ye media allowed nahi hai ("+col+" ON hai).")
	return true
}

// ==========================================
// 🚫 ANTI-STATUS: group mein status lagao to delete + AI roast
// ==========================================
func isGroupStatusMessage(v *events.Message) bool {
	if v.Message == nil {
		return false
	}
	m := v.Message.ProtoReflect()
	for _, name := range []string{"groupStatusMessage", "groupStatusMessageV2", "groupStatusMentionMessage", "statusMentionMessage"} {
		fd := m.Descriptor().Fields().ByName(protoreflect.Name(name))
		if fd != nil && m.Has(fd) {
			return true
		}
	}
	// Kuch versions mein status ContextInfo ke isGroupStatus flag se aata hai
	if ext := v.Message.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		c := ext.GetContextInfo().ProtoReflect()
		if fd := c.Descriptor().Fields().ByName("isGroupStatus"); fd != nil && c.Has(fd) && c.Get(fd).Bool() {
			return true
		}
	}
	if img := v.Message.GetImageMessage(); img != nil && img.GetContextInfo() != nil {
		c := img.GetContextInfo().ProtoReflect()
		if fd := c.Descriptor().Fields().ByName("isGroupStatus"); fd != nil && c.Has(fd) && c.Get(fd).Bool() {
			return true
		}
	}
	if vid := v.Message.GetVideoMessage(); vid != nil && vid.GetContextInfo() != nil {
		c := vid.GetContextInfo().ProtoReflect()
		if fd := c.Descriptor().Fields().ByName("isGroupStatus"); fd != nil && c.Has(fd) && c.Get(fd).Bool() {
			return true
		}
	}
	return false
}

func checkAntiStatus(client *whatsmeow.Client, v *events.Message, userIsOwner bool) bool {
	if !v.Info.IsGroup || v.Info.IsFromMe || userIsOwner || v.Message == nil {
		return false
	}
	var on bool
	if err := settingsDB.QueryRow("SELECT COALESCE(antistatus,0) FROM group_settings WHERE group_jid = ?", v.Info.Chat.User).Scan(&on); err != nil || !on {
		return false
	}
	if !isGroupStatusMessage(v) {
		return false
	}
	revokeMsg := client.BuildRevoke(v.Info.Chat, v.Info.Sender, v.Info.ID)
	_, delErr := client.SendMessage(context.Background(), v.Info.Chat, revokeMsg)
	fmt.Printf("[ANTISTATUS] group=%s sender=%s deleted=%v err=%v\n", v.Info.Chat.User, v.Info.Sender.User, delErr == nil, delErr)

	senderJID := v.Info.Sender.ToNonAD()
	num := senderJID.User
	if v.Info.SenderAlt.User != "" {
		num = v.Info.SenderAlt.User
	}
	go func() {
		roast := ""
		if r, err := askAI([]AIMessage{
			{Role: "system", Content: "Tum desi roast dost ho. Roman Urdu mein 4-5 chhoti lines ka mazahiya roast do, halki gali/slang chalegi. Family, mazhab, zaat par hamla ya dhamki bilkul nahi."},
			{Role: "user", Content: "Ek banday ne mana karne ke bawajood group mein status laga diya, status delete ho gaya hai. Usay tag karke roast karo ke yahan status lagana mana hai."},
		}); err == nil && validAIReply(r) {
			roast = strings.TrimSpace(r)
		}
		if roast == "" {
			lines := []string{
				"Oye hero, ye group hai teri status wali dukaan nahi! 😂\nStatus delete kar diya hai, agli dafa lagaya to phir yahi hoga.\nYahan sirf baat-cheet chalegi, show-off band kar.\nSamajh gaya ya phir se samjhaun, nalaiq?",
				"Lo ji, status lagane aaya tha, roast kha kar jayega! 🤣\nAnti-Status ON hai, tera status gaya dustbin mein.\nGroup ko apna poster mat samajh, chup karke baith.\nAgli dafa status lagaya to phir beizzati pakki!",
			}
			roast = lines[len(num)%len(lines)]
		}
		text := "🚫 @" + num + " *Anti-Status ON hai!*\n" + roast
		client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text: proto.String(text),
				ContextInfo: &waProto.ContextInfo{
					MentionedJID: []string{senderJID.String()},
				},
			},
		})
	}()
	return true
}

// ==========================================
// 🤖 ANTI-BOT: dusre ka bot pakdo, warning + roast, phir kick
// ==========================================
func looksLikeBotMessage(v *events.Message, text string) bool {
	if v.Message != nil {
		m := v.Message.ProtoReflect()
		for _, name := range []string{"interactiveMessage", "buttonsMessage", "listMessage", "templateMessage"} {
			if fd := m.Descriptor().Fields().ByName(protoreflect.Name(name)); fd != nil && m.Has(fd) {
				return true
			}
		}
		// ViewOnce ke andar chhupa interactive/buttons bhi bot hi bhejta hai
		if vo := v.Message.GetViewOnceMessage(); vo != nil && vo.GetMessage() != nil {
			inner := vo.GetMessage().ProtoReflect()
			for _, name := range []string{"interactiveMessage", "buttonsMessage", "listMessage", "templateMessage"} {
				if fd := inner.Descriptor().Fields().ByName(protoreflect.Name(name)); fd != nil && inner.Has(fd) {
					return true
				}
			}
		}
	}
	low := strings.ToLower(text)
	score := 0
	for _, sig := range []string{"powered by", "bot menu", "main menu", "total commands", "whatsapp bot", "md bot", "type .menu", "uptime:", "prefix:", "owner:", "runtime:"} {
		if strings.Contains(low, sig) {
			score += 2
		}
	}
	for _, sig := range []string{"╭", "╰", "⬢", "⬡", "│", "┏", "┗", "┃"} {
		if strings.Contains(text, sig) {
			score++
		}
	}
	if strings.Contains(low, "menu") && score >= 2 {
		score += 2
	}
	return score >= 4
}

func checkAntiBot(client *whatsmeow.Client, v *events.Message, text string, userIsOwner bool) bool {
	if !v.Info.IsGroup || v.Info.IsFromMe || userIsOwner || v.Message == nil {
		return false
	}
	var on bool
	if err := settingsDB.QueryRow("SELECT COALESCE(antibot,0) FROM group_settings WHERE group_jid = ?", v.Info.Chat.User).Scan(&on); err != nil || !on {
		return false
	}
	if !looksLikeBotMessage(v, text) {
		return false
	}
	// Bot wala message delete karo
	client.SendMessage(context.Background(), v.Info.Chat, client.BuildRevoke(v.Info.Chat, v.Info.Sender, v.Info.ID))

	settingsDB.Exec("CREATE TABLE IF NOT EXISTS antibot_strikes (group_jid TEXT, sender TEXT, strikes INT DEFAULT 0, last_at INT DEFAULT 0, PRIMARY KEY (group_jid, sender))")
	sender := v.Info.Sender.ToNonAD().String()
	var strikes int
	var lastAt int64
	settingsDB.QueryRow("SELECT strikes, last_at FROM antibot_strikes WHERE group_jid=? AND sender=?", v.Info.Chat.User, sender).Scan(&strikes, &lastAt)
	now := v.Info.Timestamp.Unix()
	if now == 0 {
		now = lastAt + 61
	}
	// Ek hi burst ke kai messages par foran kick nahi — pehle warning milne do
	if lastAt != 0 && now-lastAt < 60 {
		return true
	}
	strikes++
	settingsDB.Exec("INSERT INTO antibot_strikes (group_jid, sender, strikes, last_at) VALUES (?,?,?,?) ON CONFLICT(group_jid,sender) DO UPDATE SET strikes=?, last_at=?",
		v.Info.Chat.User, sender, strikes, now, strikes, now)
	fmt.Printf("[ANTIBOT] group=%s sender=%s strike=%d\n", v.Info.Chat.User, sender, strikes)

	senderJID := v.Info.Sender.ToNonAD()
	num := senderJID.User
	if v.Info.SenderAlt.User != "" {
		num = v.Info.SenderAlt.User
	}
	kick := strikes >= 2
	go func() {
		roast := ""
		prompt := "Ek banday ne group mein apna WhatsApp bot chala rakha hai, mana hai. Usay tag karke 4-5 line desi roast/gali style mein warning do: bot band karo warna kick ho jaoge."
		if kick {
			prompt = "Ek banday ko bot band karne ki warning mili thi, phir bhi bot chalaya, ab use group se kick kiya ja raha hai. 4-5 line desi roast/gali style mein uski beizzati karo."
		}
		if r, err := askAI([]AIMessage{
			{Role: "system", Content: "Tum desi roast dost ho. Roman Urdu, halki gali/slang chalegi. Family, mazhab, zaat par hamla ya dhamki bilkul nahi."},
			{Role: "user", Content: prompt},
		}); err == nil && validAIReply(r) {
			roast = strings.TrimSpace(r)
		}
		if roast == "" {
			if kick {
				roast = "Warning mili thi, phir bhi bot chalaya? Lo phir kick khao, nalaiq! 🤣\nApna bot apne ghar chalao, ye MA LEGEND ka group hai.\nYahan sirf ek hi bot chalega, wo bhi hamara.\nChalo shabash, bahar ka rasta udhar hai!"
			} else {
				roast = "Oye, ye apna bot yahan chalane aaya hai? 😂\nAnti-Bot ON hai, tera bot pakda gaya.\nBot band kar de, warna agli dafa seedha kick milega.\nSamajh gaya ya roast aur sunau?"
			}
		}
		head := "🤖🚫 @" + num + " *Anti-Bot Warning (1/2)!* Bot band karo warna kick!"
		if kick {
			head = "🤖🚫 @" + num + " *Warning ke baad bhi bot chalaya — KICK!*"
		}
		client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text:        proto.String(head + "\n" + roast),
				ContextInfo: &waProto.ContextInfo{MentionedJID: []string{senderJID.String()}},
			},
		})
		if kick {
			if _, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{senderJID}, whatsmeow.ParticipantChangeRemove); err != nil {
				fmt.Printf("[ANTIBOT] kick fail: %v\n", err)
				client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
					Conversation: proto.String("⚠️ Kick nahi ho saka — bot ko group admin banao, phir ye khud kick karega."),
				})
			} else {
				settingsDB.Exec("DELETE FROM antibot_strikes WHERE group_jid=? AND sender=?", v.Info.Chat.User, sender)
			}
		}
	}()
	return true
}

// ==========================================
// 🛡️ ANTI-BUG: crash/bug message pakdo, delete + kick + block
// ==========================================
func looksLikeBugMessage(v *events.Message, text string) (bool, string) {
	runes := []rune(text)
	if len(runes) > 8000 {
		return true, "bohat lamba message"
	}
	if strings.Count(text, "\n") > 200 {
		return true, "bohat zyada lines"
	}
	// Zalgo / combining marks aur RTL override wale crash text
	combining, rtl, invisible := 0, 0, 0
	for _, r := range runes {
		if r >= 0x0300 && r <= 0x036F || r >= 0x20D0 && r <= 0x20FF {
			combining++
		}
		if r == 0x202E || r == 0x202D || r == 0x2066 || r == 0x2067 {
			rtl++
		}
		if r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF {
			invisible++
		}
	}
	if combining > 300 {
		return true, "zalgo crash text"
	}
	if rtl > 20 {
		return true, "RTL crash text"
	}
	if invisible > 500 {
		return true, "invisible crash text"
	}
	// Ek hi character hazaron dafa
	if len(runes) > 2000 {
		counts := map[rune]int{}
		for _, r := range runes { counts[r]++ }
		for _, c := range counts {
			if c > len(runes)*8/10 {
				return true, "repeat crash text"
			}
		}
	}
	// Hadd se zyada mentions
	if v.Message != nil {
		if ext := v.Message.GetExtendedTextMessage(); ext != nil && ext.ContextInfo != nil && len(ext.ContextInfo.MentionedJID) > 200 {
			return true, "mass mention bug"
		}
	}
	return false, ""
}

func checkAntiBug(client *whatsmeow.Client, v *events.Message, text string, userIsOwner bool) bool {
	if v.Info.IsFromMe || userIsOwner || v.Message == nil {
		return false
	}
	if v.Info.Chat.Server == "newsletter" || v.Info.Chat.User == "status" {
		return false
	}
	bug, reason := looksLikeBugMessage(v, text)
	if !bug {
		return false
	}
	senderJID := v.Info.Sender.ToNonAD()
	num := senderJID.User
	if v.Info.SenderAlt.User != "" {
		num = v.Info.SenderAlt.User
	}
	fmt.Printf("[ANTIBUG] chat=...%s sender=...%s group=%v reason=%s\n", last4(v.Info.Chat.User), last4(num), v.Info.IsGroup, reason)
	go func() {
		// 1. Bug message delete
		client.SendMessage(context.Background(), v.Info.Chat, client.BuildRevoke(v.Info.Chat, v.Info.Sender, v.Info.ID))
		// 2. Group se kick
		kicked := false
		if v.Info.IsGroup {
			if _, err := client.UpdateGroupParticipants(context.Background(), v.Info.Chat, []types.JID{senderJID}, whatsmeow.ParticipantChangeRemove); err != nil {
				fmt.Printf("[ANTIBUG] kick fail: %v\n", err)
			} else {
				kicked = true
			}
		}
		// 3. Block (bot number se)
		blocked := false
		blockJID := senderJID
		if v.Info.SenderAlt.User != "" {
			blockJID = v.Info.SenderAlt.ToNonAD()
		}
		if _, err := client.UpdateBlocklist(context.Background(), blockJID, events.BlocklistChangeActionBlock, ""); err != nil {
			fmt.Printf("[ANTIBUG] block fail: %v\n", err)
		} else {
			blocked = true
		}
		msg := "🛡️🚫 *ANTI-BUG!* @" + num + " ne bug/crash message bheja (" + reason + ").\nMessage delete kar diya"
		if kicked { msg += ", group se KICK kar diya" }
		if blocked { msg += ", BLOCK bhi kar diya" }
		msg += ".\nMA LEGEND ke group mein bug chalane walon ki yahi saza hai! 🔥"
		if v.Info.IsGroup {
			client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
				ExtendedTextMessage: &waProto.ExtendedTextMessage{
					Text: proto.String(msg),
					ContextInfo: &waProto.ContextInfo{MentionedJID: []string{senderJID.String()}},
				},
			})
		}
	}()
	return true
}
