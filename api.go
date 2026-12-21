package main

import (
	"context"
	"encoding/json"
	"net/http"
	"fmt"
	"strings"
    "database/sql"
	"time"
	"io"
	"os"
	"os/exec"
	
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"go.mau.fi/whatsmeow/store"
	"sync"
	"google.golang.org/protobuf/proto"
)


// Channel queries: Android identity par desktop query argo format deti hai jo
// whatsmeow parh nahi sakta. Query ke waqt WebInfo laga kar mobile query bhejo.
var newsletterMu sync.Mutex

func withWebInfo(fn func()) {
	newsletterMu.Lock()
	defer newsletterMu.Unlock()
	store.BaseClientPayload.WebInfo = &waWa6.ClientPayload_WebInfo{
		WebSubPlatform: waWa6.ClientPayload_WebInfo_WEB_BROWSER.Enum(),
	}
	defer func() { store.BaseClientPayload.WebInfo = nil }()
	fn()
}

func fetchNewsletterInfo(client *whatsmeow.Client, jid types.JID) (*types.NewsletterMetadata, error) {
	var meta *types.NewsletterMetadata
	var err error
	withWebInfo(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		meta, err = client.GetNewsletterInfo(ctx, jid)
	})
	return meta, err
}

func fetchNewsletterInfoInvite(client *whatsmeow.Client, code string) (*types.NewsletterMetadata, error) {
	var meta *types.NewsletterMetadata
	var err error
	withWebInfo(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		meta, err = client.GetNewsletterInfoWithInvite(ctx, code)
	})
	return meta, err
}

func fetchSubscribedNewsletters(client *whatsmeow.Client) ([]*types.NewsletterMetadata, error) {
	var list []*types.NewsletterMetadata
	var err error
	withWebInfo(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		list, err = client.GetSubscribedNewsletters(ctx)
	})
	return list, err
}

func followNewsletter(client *whatsmeow.Client, jid types.JID) error {
	var err error
	withWebInfo(func() { ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second); defer cancel(); err = client.FollowNewsletter(ctx, jid) })
	return err
}

// ==========================================
// 🛠️ SMART JID PARSER (یہ کلین نمبر کو واٹس ایپ کے قابل بنائے گا)
// ==========================================
// WhatsApp ab kuch chats ko hidden ID (LID) se bhejta hai, asli number nahi dikhata.
// Ye helper LID ko asli phone number mein badalta hai agar mapping mojood ho.
func resolveLIDToPN(client *whatsmeow.Client, jid types.JID) types.JID {
	if client == nil || jid.Server != types.HiddenUserServer {
		return jid
	}
	if client.Store != nil && client.Store.LIDs != nil {
		if pn, err := client.Store.LIDs.GetPNForLID(context.Background(), jid); err == nil && !pn.IsEmpty() {
			return pn.ToNonAD()
		}
	}
	return jid
}

func looksLikeLID(num string) bool {
	if len(num) < 14 {
		return false
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Panel se aane wali chat ID ko sahi WhatsApp JID mein badlo:
// bare LID number ho to pehle asli number dhoondo, warna @lid par bhejo.
func resolveChatJID(client *whatsmeow.Client, chatJID string) types.JID {
	clean := strings.Split(strings.Split(chatJID, "@")[0], ":")[0]
	if !strings.Contains(chatJID, "@") && looksLikeLID(clean) {
		lidJID := types.JID{User: clean, Server: types.HiddenUserServer}
		return resolveLIDToPN(client, lidJID)
	}
	return resolveLIDToPN(client, parseSmartJID(chatJID))
}

func parseSmartJID(jidStr string) types.JID {
	if jidStr == "" {
		return types.EmptyJID
	}
	// اگر نمبر میں @ نہیں ہے تو سمجھو یہ کلین نمبر ہے، اسے فارمیٹ کرو
	if !strings.Contains(jidStr, "@") {
		if strings.Contains(jidStr, "-") {
			jidStr += "@g.us" // گروپ کے لیے
		} else if jidStr == "status" {
			jidStr += "@broadcast" // سٹیٹس کے لیے
		} else {
			jidStr += "@s.whatsapp.net" // نارمل یوزر کے لیے
		}
	}
	parsed, _ := types.ParseJID(jidStr)
	return parsed
}

// ==========================================
// 📥 1. GET CHATS LIST API
// ==========================================
func GetChatsAPI(w http.ResponseWriter, r *http.Request) {
	if CRMDB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Database connected nahi hai (DATABASE_URL check karo)")
		return
	}
	botJid := r.URL.Query().Get("bot_jid")
	if botJid == "" {
		http.Error(w, "bot_jid required", http.StatusBadRequest)
		return
	}

	rows, err := CRMDB.Query(`
		SELECT c.chat_jid, c.last_message, c.updated_at, ct.push_name 
		FROM crm_chats c 
		LEFT JOIN crm_contacts ct ON c.chat_jid = ct.user_jid AND c.bot_jid = ct.bot_jid 
		WHERE c.bot_jid = $1 ORDER BY c.updated_at DESC
	`, botJid)

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	// 🔍 بوٹ کا سیشن نکالیں تاکہ DP فیچ کر سکیں
	clientsMutex.RLock()
	botClient := activeClients[botJid]
	clientsMutex.RUnlock()

	chats := []map[string]interface{}{}
	for rows.Next() {
		var chatJid, lastMsg string
		var updatedAt int64
		var pushName sql.NullString
		rows.Scan(&chatJid, &lastMsg, &updatedAt, &pushName)

		name := chatJid
		if pushName.Valid && pushName.String != "" {
			name = pushName.String
		}

		// LID wali purani chat ko asli number par le aao (display + merge)
		phoneNumber := ""
		if looksLikeLID(chatJid) && botClient != nil {
			lidJID := types.JID{User: chatJid, Server: types.HiddenUserServer}
			if pn := resolveLIDToPN(botClient, lidJID); pn.Server != types.HiddenUserServer {
				phoneNumber = pn.User
				// DB mein bhi LID chat ko asli number wali chat mein merge kar do
				CRMDB.Exec("UPDATE crm_messages SET chat_jid = $1 WHERE bot_jid = $2 AND chat_jid = $3", phoneNumber, botJid, chatJid)
				CRMDB.Exec("DELETE FROM crm_chats WHERE bot_jid = $1 AND chat_jid = $2", botJid, chatJid)
				CRMDB.Exec("INSERT INTO crm_chats (bot_jid, chat_jid, last_message, updated_at) VALUES ($1, $2, $3, $4) ON CONFLICT (bot_jid, chat_jid) DO UPDATE SET last_message = EXCLUDED.last_message, updated_at = EXCLUDED.updated_at", botJid, phoneNumber, lastMsg, updatedAt)
				chatJid = phoneNumber
				if name == lidJID.User {
					name = phoneNumber
				}
			}
		}
		// Naam ab bhi number hai to contacts se naam dhoondo
		if botClient != nil && (name == chatJid || looksLikeLID(name)) {
			for _, candidate := range []types.JID{
				{User: chatJid, Server: types.DefaultUserServer},
				{User: chatJid, Server: types.HiddenUserServer},
			} {
				if contact, err := botClient.Store.Contacts.GetContact(context.Background(), candidate); err == nil && contact.Found {
					if contact.FullName != "" {
						name = contact.FullName
						break
					} else if contact.PushName != "" {
						name = contact.PushName
						break
					}
				}
			}
		}

		// 🖼️ Profile Picture Fetch Logic
		dpUrl := ""
		if botClient != nil {
			targetJid := resolveChatJID(botClient, chatJid)
			
			picInfo, err := botClient.GetProfilePictureInfo(context.Background(), targetJid, &whatsmeow.GetProfilePictureParams{
				Preview: true,
			})
			if err == nil && picInfo != nil {
				dpUrl = picInfo.URL
			}
		}

		chats = append(chats, map[string]interface{}{
			"chat_jid":     chatJid, // 👈 یہ ہمیشہ کلین ہوگا کیونکہ DB میں کلین ہے
			"push_name":    name,
			"last_message": lastMsg,
			"updated_at":   updatedAt,
			"dp_url":       dpUrl,
			"phone_number": phoneNumber,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(chats)
}
// ==========================================
// 📥 2. GET MESSAGES API
// ==========================================

func GetMessagesAPI(w http.ResponseWriter, r *http.Request) {
	botJID := r.URL.Query().Get("bot_jid")
	chatJID := r.URL.Query().Get("chat_jid")

	if botJID == "" || chatJID == "" || CRMDB == nil {
		http.Error(w, "Missing parameters", http.StatusBadRequest)
		return
	}

	rows, err := CRMDB.Query("SELECT msg_id, sender_jid, message_text, media_url, media_type, quoted_msg_id, quoted_text, quoted_media_type, is_status, timestamp FROM crm_messages WHERE bot_jid = $1 AND chat_jid = $2 ORDER BY timestamp ASC", botJID, chatJID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	messages := []map[string]interface{}{}
	for rows.Next() {
		var msgID, sender, text, mediaUrl, mediaType string
		var quotedMsgID, quotedText, quotedMediaType sql.NullString 
		var isStatus bool
		var ts int64
		
		rows.Scan(&msgID, &sender, &text, &mediaUrl, &mediaType, &quotedMsgID, &quotedText, &quotedMediaType, &isStatus, &ts)
		
		messages = append(messages, map[string]interface{}{
			"msg_id":            msgID, 
			"sender_jid":        sender, // 👈 کلین جائے گا
			"text":              text,
			"media_url":         mediaUrl, 
			"media_type":        mediaType, 
			"quoted_msg_id":     quotedMsgID.String,     
			"quoted_text":       quotedText.String,      
			"quoted_media_type": quotedMediaType.String, 
			"is_status":         isStatus, 
			"timestamp":         ts,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(messages)
}

// ==========================================
// 🚀 3. SEND MESSAGE & REPLY API
// ==========================================
type SendMsgReq struct {
	BotJID           string `json:"bot_jid"`
	ChatJID          string `json:"chat_jid"`
	Text             string `json:"text"`
	ReplyToMsgID     string `json:"reply_to_msg_id"`     
	ReplyParticipant string `json:"reply_participant"` 
}

func SendMessageAPI(w http.ResponseWriter, r *http.Request) {
	var req SendMsgReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()

	if !exists || client == nil {
		http.Error(w, "Bot session not found or inactive", http.StatusNotFound)
		return
	}

	// 🚀 Smart Parser استعمال کیا تاکہ کلین نمبر واٹس ایپ سرور تک جا سکے
	targetJID := resolveChatJID(client, req.ChatJID)

	// میسج بلڈ کریں
	msgToSend := &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String(req.Text),
		},
	}

	// 💬 اگر ریپلائی (Quote) کیا گیا ہے تو ContextInfo ایڈ کریں
	if req.ReplyToMsgID != "" && req.ReplyParticipant != "" {
		participantJID := parseSmartJID(req.ReplyParticipant) // 🚀 Smart Parser
		msgToSend.ExtendedTextMessage.ContextInfo = &waE2E.ContextInfo{
			StanzaID:    proto.String(req.ReplyToMsgID),
			Participant: proto.String(participantJID.String()),
		}
	}

	// میسج سینڈ کریں
	resp, err := client.SendMessage(context.Background(), targetJID, msgToSend)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	
	// Add message to local DB since we sent it (save.go والا فنکشن اسے خود کلین کر دے گا)
	go ProcessAndSaveMessage(client, req.BotJID, resp.ID, req.ChatJID, req.BotJID, "Me", req.Text, false, false, "", nil, resp.Timestamp.Unix(), req.ReplyToMsgID, "", "")

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success", "msg_id": resp.ID})
}

// ==========================================
// 🗑️ 4. CLEAR BOT HISTORY API
// ==========================================
type ClearHistoryReq struct {
	BotJID string `json:"bot_jid"`
}

func ClearBotHistoryAPI(w http.ResponseWriter, r *http.Request) {
	var req ClearHistoryReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	if CRMDB == nil {
		http.Error(w, "Database not connected", http.StatusInternalServerError)
		return
	}

	if req.BotJID == "" {
		http.Error(w, "bot_jid is required", http.StatusBadRequest)
		return
	}

	req.BotJID = strings.Split(req.BotJID, "@")[0] // 🚀 کلین کیا

	_, err1 := CRMDB.Exec("DELETE FROM crm_messages WHERE bot_jid = $1", req.BotJID)
	_, err2 := CRMDB.Exec("DELETE FROM crm_chats WHERE bot_jid = $1", req.BotJID)
	_, err3 := CRMDB.Exec("DELETE FROM crm_contacts WHERE bot_jid = $1", req.BotJID)

	if err1 != nil || err2 != nil || err3 != nil {
		fmt.Printf("⚠️ Error clearing history for %s: %v, %v, %v\n", req.BotJID, err1, err2, err3)
		http.Error(w, "Failed to clear history from database", http.StatusInternalServerError)
		return
	}

	fmt.Printf("🧹 [HISTORY CLEARED] All chat data deleted for bot: %s\n", req.BotJID)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "success",
		"message": "All history cleared successfully for " + req.BotJID,
	})
}

// ==========================================
// 🔐 5. AUTH & ADMIN APIs (VIP CRM Logic)
// ==========================================

type LoginReq struct {
	Key string `json:"key"`
}

func LoginAPI(w http.ResponseWriter, r *http.Request) {
	var req LoginReq
	json.NewDecoder(r.Body).Decode(&req)
	w.Header().Set("Content-Type", "application/json")

	// Admin login: key code mein hardcode nahi, ADMIN_KEY env se aati hai.
	if isValidAdminKey(req.Key) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "success", "is_admin": true, "auto_allow": true, "allowed_bots": []string{}, "panel_access": true,
		})
		return
	}

	if CRMDB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Database connected nahi hai (DATABASE_URL check karo)")
		return
	}

	var allowedBotsStr string
	var autoAllow, isAdmin bool
	err := CRMDB.QueryRow("SELECT allowed_bots, auto_allow, is_admin FROM crm_vip_keys WHERE key_string = $1", req.Key).Scan(&allowedBotsStr, &autoAllow, &isAdmin)

	if err == sql.ErrNoRows {
		writeJSONError(w, http.StatusUnauthorized, "Invalid Access Key")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Database error")
		return
	}

	allowedBots := []string{}
	json.Unmarshal([]byte(allowedBotsStr), &allowedBots)
	if allowedBots == nil {
		allowedBots = []string{}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "success", "is_admin": isAdmin, "auto_allow": autoAllow, "allowed_bots": allowedBots, "panel_access": false,
	})
}

func GetActiveBotsAPI(w http.ResponseWriter, r *http.Request) {
	clientsMutex.RLock()
	bots := []string{}
	for jid := range activeClients {
		bots = append(bots, strings.Split(jid, "@")[0]) // 🚀 کلین کیا
	}
	clientsMutex.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(bots)
}

type CreateKeyReq struct {
	Key         string   `json:"key"`
	AllowedBots []string `json:"allowed_bots"`
	AutoAllow   bool     `json:"auto_allow"`
	IsAdmin     bool     `json:"is_admin"`
}

func CreateKeyAPI(w http.ResponseWriter, r *http.Request) {
	if CRMDB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Database connected nahi hai (DATABASE_URL check karo)")
		return
	}
	var req CreateKeyReq
	json.NewDecoder(r.Body).Decode(&req)
	req.Key = strings.TrimSpace(req.Key)
	if req.Key == "" {
		writeJSONError(w, http.StatusBadRequest, "Key khali nahi ho sakti")
		return
	}

	if req.AllowedBots == nil {
		req.AllowedBots = []string{}
	}

	botsJSON, _ := json.Marshal(req.AllowedBots)
	timestamp := time.Now().Unix()

	_, err := CRMDB.Exec("INSERT INTO crm_vip_keys (key_string, allowed_bots, auto_allow, is_admin, created_at) VALUES ($1, $2, $3, $4, $5)",
		req.Key, string(botsJSON), req.AutoAllow, req.IsAdmin, timestamp)

	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func GetKeysAPI(w http.ResponseWriter, r *http.Request) {
	if CRMDB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Database connected nahi hai (DATABASE_URL check karo)")
		return
	}
	rows, err := CRMDB.Query("SELECT key_string, allowed_bots, auto_allow, is_admin FROM crm_vip_keys ORDER BY created_at DESC")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Database error")
		return
	}
	defer rows.Close()

	keys := []map[string]interface{}{}
	for rows.Next() {
		var keyStr, botsStr string
		var autoAllow, isAdmin bool
		rows.Scan(&keyStr, &botsStr, &autoAllow, &isAdmin)

		botsList := []string{}
		json.Unmarshal([]byte(botsStr), &botsList)
		if botsList == nil {
			botsList = []string{}
		}

		keys = append(keys, map[string]interface{}{
			"key": keyStr, "allowed_bots": botsList, "auto_allow": autoAllow, "is_admin": isAdmin,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(keys)
}

type EditKeyReq struct {
	Key         string   `json:"key"`
	AllowedBots []string `json:"allowed_bots"`
	AutoAllow   bool     `json:"auto_allow"`
	IsAdmin     *bool    `json:"is_admin"`
}

func EditKeyAPI(w http.ResponseWriter, r *http.Request) {
	if CRMDB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Database connected nahi hai (DATABASE_URL check karo)")
		return
	}
	var req EditKeyReq
	json.NewDecoder(r.Body).Decode(&req)
	if strings.TrimSpace(req.Key) == "" {
		writeJSONError(w, http.StatusBadRequest, "Key khali nahi ho sakti")
		return
	}
	if req.AllowedBots == nil {
		req.AllowedBots = []string{}
	}

	botsJSON, _ := json.Marshal(req.AllowedBots)
	var err error
	if req.IsAdmin != nil {
		_, err = CRMDB.Exec("UPDATE crm_vip_keys SET allowed_bots = $1, auto_allow = $2, is_admin = $3 WHERE key_string = $4", string(botsJSON), req.AutoAllow, *req.IsAdmin, req.Key)
	} else {
		_, err = CRMDB.Exec("UPDATE crm_vip_keys SET allowed_bots = $1, auto_allow = $2 WHERE key_string = $3", string(botsJSON), req.AutoAllow, req.Key)
	}

	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Database error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func DeleteKeyAPI(w http.ResponseWriter, r *http.Request) {
	if CRMDB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Database connected nahi hai (DATABASE_URL check karo)")
		return
	}
	keyStr := r.URL.Query().Get("key")
	if strings.TrimSpace(keyStr) == "" {
		writeJSONError(w, http.StatusBadRequest, "Key khali nahi ho sakti")
		return
	}
	if _, err := CRMDB.Exec("DELETE FROM crm_vip_keys WHERE key_string = $1", keyStr); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Database error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

// ==========================================
// 🚀 6. NEW WHATSAPP CLONE APIs
// ==========================================

type DeleteMsgReq struct {
	BotJID    string `json:"bot_jid"`
	ChatJID   string `json:"chat_jid"`
	MsgID     string `json:"msg_id"`
	Everyone  bool   `json:"everyone"`
}

func DeleteMessageAPI(w http.ResponseWriter, r *http.Request) {
	var req DeleteMsgReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()

	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}

	chatJID := resolveChatJID(client, req.ChatJID)
	
	if req.Everyone {
		revokeMsg := client.BuildRevoke(chatJID, types.EmptyJID, req.MsgID)
		_, err := client.SendMessage(context.Background(), chatJID, revokeMsg)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	
	if CRMDB != nil {
	   CRMDB.Exec("DELETE FROM crm_messages WHERE msg_id = $1", req.MsgID)
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

type DeleteChatReq struct {
	BotJID  string `json:"bot_jid"`
	ChatJID string `json:"chat_jid"`
}

func DeleteChatAPI(w http.ResponseWriter, r *http.Request) {
	var req DeleteChatReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()

	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}

	req.BotJID = strings.Split(req.BotJID, "@")[0]
	req.ChatJID = strings.Split(req.ChatJID, "@")[0]

	if CRMDB != nil {
	   CRMDB.Exec("DELETE FROM crm_chats WHERE bot_jid = $1 AND chat_jid = $2", req.BotJID, req.ChatJID)
	   CRMDB.Exec("DELETE FROM crm_messages WHERE bot_jid = $1 AND chat_jid = $2", req.BotJID, req.ChatJID)
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

type ReactionReq struct {
	BotJID  string `json:"bot_jid"`
	ChatJID string `json:"chat_jid"`
	MsgID   string `json:"msg_id"`
	Emoji   string `json:"emoji"`
}

func SendReactionAPI(w http.ResponseWriter, r *http.Request) {
	var req ReactionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()

	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}

	chatJID := resolveChatJID(client, req.ChatJID)
	
	msg := client.BuildReaction(chatJID, types.EmptyJID, req.MsgID, req.Emoji)
	_, err := client.SendMessage(context.Background(), chatJID, msg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

type BlockUserReq struct {
	BotJID  string `json:"bot_jid"`
	UserJID string `json:"user_jid"`
	Block   bool   `json:"block"`
}

func BlockUserAPI(w http.ResponseWriter, r *http.Request) {
	var req BlockUserReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()

	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}

	userJID := resolveChatJID(client, req.UserJID)
	
	var err error
	if req.Block {
		_, err = client.UpdateBlocklist(context.Background(), userJID, events.BlocklistChangeActionBlock, "")
	} else {
		_, err = client.UpdateBlocklist(context.Background(), userJID, events.BlocklistChangeActionUnblock, "")
	}
	
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func SendMediaAPI(w http.ResponseWriter, r *http.Request) {
	err := r.ParseMultipartForm(10 << 20) // 10 MB limit
	if err != nil {
		http.Error(w, "Unable to parse form", http.StatusBadRequest)
		return
	}

	botJID := r.FormValue("bot_jid")
	chatJIDStr := r.FormValue("chat_jid")
	mediaType := r.FormValue("media_type")
	replyToMsgId := r.FormValue("reply_to_msg_id")
	replyParticipant := r.FormValue("reply_participant")

	file, handler, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "Error retrieving the file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	fileBytes, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "Error reading the file", http.StatusInternalServerError)
		return
	}

	clientsMutex.RLock()
	client, exists := activeClients[botJID]
	clientsMutex.RUnlock()

	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}

	chatJID := resolveChatJID(client, chatJIDStr)

	// 🔥 VIP JUGAAD: بالکل .toptt کمانڈ والی FFmpeg کنورژن لاجک!
	// 🔥 VIP JUGAAD: بالکل .toptt کمانڈ والی FFmpeg کنورژن لاجک!
	if mediaType == "audio" {
		tempIn := fmt.Sprintf("./data/api_audio_in_%d.tmp", time.Now().UnixNano())
		tempOut := fmt.Sprintf("./data/api_audio_out_%d.ogg", time.Now().UnixNano())

		// فرنٹ اینڈ سے آنے والی کچی آڈیو کو لکھیں
		os.WriteFile(tempIn, fileBytes, 0644)
		
		// 🚀 100% WHATSAPP PTT FIX: -ac 1 (Mono) اور -ar 24000 کا اضافہ کر دیا گیا ہے
		cmdErr := exec.Command("ffmpeg", "-y", "-i", tempIn, 
			"-c:a", "libopus", 
			"-b:a", "32k", 
			"-vbr", "on", 
			"-compression_level", "10", 
			"-frame_duration", "20", 
			"-application", "voip", 
			"-ac", "1",           // 👈 یہ سب سے اہم ہے! (سٹیریو کو مونو میں بدل دے گا)
			"-ar", "24000",       // 👈 واٹس ایپ کا سٹینڈرڈ سیمپل ریٹ
			tempOut).Run()
		
		if cmdErr == nil {
			convertedBytes, readErr := os.ReadFile(tempOut)
			if readErr == nil && len(convertedBytes) > 0 {
				fileBytes = convertedBytes // 👈 پرانی آڈیو کی جگہ واٹس ایپ والی آڈیو رکھ دی
				fmt.Println("✅ API Audio successfully converted to WhatsApp Mono PTT!")
			}
		} else {
			fmt.Printf("⚠️ FFmpeg conversion failed for API audio: %v\n", cmdErr)
		}
		
		// فائلز ڈیلیٹ کرنا نہ بھولیں تاکہ سرور نہ بھرے
		os.Remove(tempIn)
		os.Remove(tempOut) 
	}

	// 1. Upload media to WhatsApp server
	var waMediaType whatsmeow.MediaType
	switch mediaType {
	case "image":
		waMediaType = whatsmeow.MediaImage
	case "video":
		waMediaType = whatsmeow.MediaVideo
	case "audio":
		waMediaType = whatsmeow.MediaAudio
	case "document":
		waMediaType = whatsmeow.MediaDocument
	default:
		waMediaType = whatsmeow.MediaDocument
	}

	resp, err := client.Upload(context.Background(), fileBytes, waMediaType)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to upload media: %v", err), http.StatusInternalServerError)
		return
	}

	// 2. Build the message
	msgToSend := &waE2E.Message{}

	switch mediaType {
	case "image":
		msgToSend.ImageMessage = &waE2E.ImageMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(http.DetectContentType(fileBytes)),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(fileBytes))),
		}
	case "video":
		msgToSend.VideoMessage = &waE2E.VideoMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(http.DetectContentType(fileBytes)),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(fileBytes))),
		}
	case "audio":
		msgToSend.AudioMessage = &waE2E.AudioMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String("audio/ogg; codecs=opus"),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(fileBytes))),
			PTT:           proto.Bool(true), // 👈 اب یہ چلے گی!
		}
	default:
		msgToSend.DocumentMessage = &waE2E.DocumentMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(http.DetectContentType(fileBytes)),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(fileBytes))),
			FileName:      proto.String(handler.Filename),
		}
	}

	// 3. Add Reply Context if present
	if replyToMsgId != "" && replyParticipant != "" {
		participantJID := parseSmartJID(replyParticipant) 
		contextInfo := &waE2E.ContextInfo{
			StanzaID:    proto.String(replyToMsgId),
			Participant: proto.String(participantJID.String()),
		}

		if msgToSend.ImageMessage != nil {
			msgToSend.ImageMessage.ContextInfo = contextInfo
		} else if msgToSend.VideoMessage != nil {
			msgToSend.VideoMessage.ContextInfo = contextInfo
		} else if msgToSend.AudioMessage != nil {
			msgToSend.AudioMessage.ContextInfo = contextInfo
		} else if msgToSend.DocumentMessage != nil {
			msgToSend.DocumentMessage.ContextInfo = contextInfo
		}
	}

	// 4. Send the message
	sendResp, err := client.SendMessage(context.Background(), chatJID, msgToSend)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to send message: %v", err), http.StatusInternalServerError)
		return
	}

	// 5. Save to local DB natively
	go ProcessAndSaveMessage(client, botJID, sendResp.ID, chatJIDStr, botJID, "Me", "", false, true, mediaType, nil, sendResp.Timestamp.Unix(), replyToMsgId, "", "")

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success", "msg_id": sendResp.ID})
}


func getExtension(mediaType string) string {
	switch mediaType {
	case "image": return ".jpg"
	case "video": return ".mp4"
	case "audio": return ".ogg" 
	case "document": return ".bin"
	case "sticker": return ".webp" 
	default: return ".dat"
	}
}


// Groups + Channels list (panel ke liye)
func GetGroupsChannelsAPI(w http.ResponseWriter, r *http.Request) {
	botJID := r.URL.Query().Get("bot_jid")
	clientsMutex.RLock()
	client, exists := activeClients[botJID]
	clientsMutex.RUnlock()
	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}
	type item struct {
		JID     string `json:"jid"`
		Name    string `json:"name"`
		Members int    `json:"members"`
		Kind    string `json:"kind"`
	}
	groups := []item{}
	gctx, gcancel := context.WithTimeout(context.Background(), 10*time.Second)
	gs, gerr := client.GetJoinedGroups(gctx)
	gcancel()
	if gerr == nil {
		for _, g := range gs {
			name := g.Name
			if name == "" {
				name = g.JID.User
			}
			groups = append(groups, item{JID: g.JID.String(), Name: name, Members: g.ParticipantCount, Kind: "group"})
		}
	}
	channels := []item{}
	chanErr := ""
	if ns, err := fetchSubscribedNewsletters(client); err != nil {
		chanErr = err.Error()
		fmt.Printf("⚠️ Channels load error: %v\n", err)
	} else {
		for _, n := range ns {
			name := n.ThreadMeta.Name.Text
			if name == "" {
				name = n.ID.User
			}
			channels = append(channels, item{JID: n.ID.String(), Name: name, Members: n.ThreadMeta.SubscriberCount, Kind: "channel"})
		}
	}
	// MA ka apna channel auto-add (link dalne ki zaroorat nahi)
	if len(channels) == 0 {
		if meta, merr := fetchNewsletterInfoInvite(client, "0029VarS46O3QxRtTZO0z60x"); merr == nil {
			followNewsletter(client, meta.ID)
			name := meta.ThreadMeta.Name.Text
			if name == "" {
				name = "LEGEND x HINA Channel"
			}
			channels = append(channels, item{JID: meta.ID.String(), Name: name, Members: meta.ThreadMeta.SubscriberCount, Kind: "channel"})
			if CRMDB != nil {
				CRMDB.Exec("CREATE TABLE IF NOT EXISTS panel_channels (jid TEXT PRIMARY KEY, name TEXT, members INT DEFAULT 0)")
				CRMDB.Exec("INSERT INTO panel_channels (jid, name, members) VALUES ($1,$2,$3) ON CONFLICT (jid) DO UPDATE SET name=$2, members=$3",
					meta.ID.String(), name, meta.ThreadMeta.SubscriberCount)
			}
		}
	}
	if CRMDB != nil {
		CRMDB.Exec("CREATE TABLE IF NOT EXISTS panel_channels (jid TEXT PRIMARY KEY, name TEXT, members INT DEFAULT 0)")
		if rows, rerr := CRMDB.Query("SELECT jid, name, members FROM panel_channels"); rerr == nil {
			seen := map[string]bool{}
			for _, c := range channels {
				seen[c.JID] = true
			}
			for rows.Next() {
				var it item
				it.Kind = "channel"
				if rows.Scan(&it.JID, &it.Name, &it.Members) == nil && !seen[it.JID] {
					if len(channels) < 5 && (it.Name == "" || it.Name == "Channel" || strings.Trim(it.Name, "0123456789") == "") {
						if jid, jerr := types.ParseJID(it.JID); jerr == nil {
							meta, merr := fetchNewsletterInfo(client, jid)
							fmt.Printf("📢 [CHANNEL INFO] %s name=%q err=%v\n", it.JID, func() string { if meta != nil { return meta.ThreadMeta.Name.Text }; return "" }(), merr)
							if merr == nil && meta != nil && meta.ThreadMeta.Name.Text != "" {
								it.Name = meta.ThreadMeta.Name.Text
								it.Members = meta.ThreadMeta.SubscriberCount
								CRMDB.Exec("UPDATE panel_channels SET name=$1, members=$2 WHERE jid=$3", it.Name, it.Members, it.JID)
							}
						}
					}
					if it.Name == "" || strings.Trim(it.Name, "0123456789") == "" {
						it.Name = "📢 Channel"
					}
					channels = append(channels, it)
				}
			}
			rows.Close()
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"groups": groups, "channels": channels, "channels_error": chanErr})
}


// Group members list + promote/demote/remove/add (panel)
func GroupMembersAPI(w http.ResponseWriter, r *http.Request) {
	botJID := r.URL.Query().Get("bot_jid")
	groupJIDStr := r.URL.Query().Get("group_jid")
	clientsMutex.RLock()
	client, exists := activeClients[botJID]
	clientsMutex.RUnlock()
	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}
	gjid, err := types.ParseJID(groupJIDStr)
	if err != nil {
		http.Error(w, "Group JID ghalat hai", http.StatusBadRequest)
		return
	}
	info, err := client.GetGroupInfo(context.Background(), gjid)
	if err != nil {
		http.Error(w, "Group info nahi mila: "+err.Error(), http.StatusInternalServerError)
		return
	}
	type member struct {
		JID     string `json:"jid"`
		Number  string `json:"number"`
		Name    string `json:"name"`
		IsAdmin bool   `json:"is_admin"`
		IsSuper bool   `json:"is_super"`
	}
	members := []member{}
	for _, pt := range info.Participants {
		pn := resolveLIDToPN(client, pt.JID)
		name := pt.DisplayName
		if name == "" && client.Store != nil && client.Store.Contacts != nil {
			if c, cerr := client.Store.Contacts.GetContact(context.Background(), pn); cerr == nil && c.Found {
				name = c.PushName
				if c.FullName != "" {
					name = c.FullName
				}
			}
		}
		members = append(members, member{JID: pt.JID.String(), Number: pn.User, Name: name, IsAdmin: pt.IsAdmin, IsSuper: pt.IsSuperAdmin})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"name": info.Name, "members": members})
}

func GroupMemberActionAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BotJID    string `json:"bot_jid"`
		GroupJID  string `json:"group_jid"`
		MemberJID string `json:"member_jid"`
		Action    string `json:"action"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()
	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}
	gjid, err := types.ParseJID(req.GroupJID)
	if err != nil {
		http.Error(w, "Group JID ghalat hai", http.StatusBadRequest)
		return
	}
	var mjid types.JID
	if strings.Contains(req.MemberJID, "@") {
		mjid, err = types.ParseJID(req.MemberJID)
		if err != nil {
			http.Error(w, "Member JID ghalat hai", http.StatusBadRequest)
			return
		}
	} else {
		num := strings.TrimPrefix(strings.TrimSpace(req.MemberJID), "+")
		mjid = types.NewJID(num, types.DefaultUserServer)
	}
	var action whatsmeow.ParticipantChange
	switch req.Action {
	case "promote":
		action = whatsmeow.ParticipantChangePromote
	case "demote":
		action = whatsmeow.ParticipantChangeDemote
	case "remove":
		action = whatsmeow.ParticipantChangeRemove
	case "add":
		action = whatsmeow.ParticipantChangeAdd
	default:
		http.Error(w, "Action ghalat hai", http.StatusBadRequest)
		return
	}
	if _, err := client.UpdateGroupParticipants(context.Background(), gjid, []types.JID{mjid}, action); err != nil {
		http.Error(w, "Action nahi hua: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}


// Channel link se add + follow (panel)
func FollowChannelAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BotJID string `json:"bot_jid"`
		Link   string `json:"link"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	clientsMutex.RLock()
	client, exists := activeClients[req.BotJID]
	clientsMutex.RUnlock()
	if !exists || client == nil {
		http.Error(w, "Bot session not found", http.StatusNotFound)
		return
	}
	code := strings.TrimSpace(req.Link)
	code = strings.TrimPrefix(code, "https://whatsapp.com/channel/")
	code = strings.TrimPrefix(code, "http://whatsapp.com/channel/")
	code = strings.Split(code, "?")[0]
	code = strings.Split(code, "/")[0]
	if code == "" {
		http.Error(w, "Channel link ghalat hai", http.StatusBadRequest)
		return
	}
	meta, err := fetchNewsletterInfoInvite(client, code)
	if err != nil {
		http.Error(w, "Channel nahi mila: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := followNewsletter(client, meta.ID); err != nil {
		fmt.Printf("⚠️ Follow channel: %v\n", err)
	}
	name := meta.ThreadMeta.Name.Text
	if name == "" {
		name = meta.ID.User
	}
	if CRMDB != nil {
		CRMDB.Exec("CREATE TABLE IF NOT EXISTS panel_channels (jid TEXT PRIMARY KEY, name TEXT, members INT DEFAULT 0)")
		CRMDB.Exec("INSERT INTO panel_channels (jid, name, members) VALUES ($1,$2,$3) ON CONFLICT (jid) DO UPDATE SET name=$2, members=$3",
			meta.ID.String(), name, meta.ThreadMeta.SubscriberCount)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "name": name, "jid": meta.ID.String()})
}

func RenameChannelAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JID  string `json:"jid"`
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.JID == "" || strings.TrimSpace(req.Name) == "" {
		http.Error(w, `{"error":"jid aur name chahiye"}`, 400)
		return
	}
	CRMDB.Exec("CREATE TABLE IF NOT EXISTS panel_channels (jid TEXT PRIMARY KEY, name TEXT, members INT DEFAULT 0)")
	CRMDB.Exec("INSERT INTO panel_channels (jid, name, members) VALUES ($1,$2,0) ON CONFLICT (jid) DO UPDATE SET name=$2", req.JID, strings.TrimSpace(req.Name))
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

func MediaAPI(w http.ResponseWriter, r *http.Request) {
	msgID := r.URL.Query().Get("msg_id")
	if msgID == "" || CRMDB == nil {
		http.NotFound(w, r)
		return
	}
	var mediaType string
	var data []byte
	err := CRMDB.QueryRow("SELECT media_type, data FROM crm_media WHERE msg_id=$1", msgID).Scan(&mediaType, &data)
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	ct := "application/octet-stream"
	switch {
	case strings.Contains(mediaType, "image") || strings.Contains(mediaType, "sticker"):
		ct = http.DetectContentType(data)
	case strings.Contains(mediaType, "video"):
		ct = "video/mp4"
	case strings.Contains(mediaType, "audio") || strings.Contains(mediaType, "ptt") || strings.Contains(mediaType, "voice"):
		ct = "audio/ogg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(data)
}
