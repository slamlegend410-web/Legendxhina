package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// ---------- Panel bot settings ----------
func BotSettingsAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		botJID := r.URL.Query().Get("bot_jid")
		clientsMutex.RLock()
		client, ok := activeClients[botJID]
		clientsMutex.RUnlock()
		if !ok {
			http.Error(w, `{"error":"bot nahi mila"}`, 404)
			return
		}
		s := getBotSettings(client)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"prefix": s.Prefix, "mode": s.Mode,
			"always_online": s.AlwaysOnline, "auto_read": s.AutoRead,
			"auto_react": s.AutoReact, "anti_delete": s.PrivateAntiDelete,
			"anti_vv": s.AntiVV, "anti_dm": s.AntiDM, "anti_call": s.AntiCall,
		})
		return
	}
	var req struct {
		BotJID string `json:"bot_jid"`
		Field  string `json:"field"`
		Value  string `json:"value"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, `{"error":"bad request"}`, 400)
		return
	}
	allowed := map[string]bool{"prefix": true, "mode": true, "always_online": true,
		"auto_read": true, "auto_react": true, "private_antidelete": true,
		"anti_vv": true, "anti_dm": true, "anti_call": true}
	if !allowed[req.Field] {
		http.Error(w, `{"error":"field allowed nahi"}`, 400)
		return
	}
	settingsDB.Exec("INSERT OR IGNORE INTO bot_settings (jid, uptime_start) VALUES (?, ?)", req.BotJID, time.Now().Unix())
	if req.Field == "prefix" || req.Field == "mode" {
		settingsDB.Exec(fmt.Sprintf("UPDATE bot_settings SET %s = ? WHERE jid = ?", req.Field), req.Value, req.BotJID)
	} else {
		val := 0
		if req.Value == "true" || req.Value == "1" {
			val = 1
		}
		settingsDB.Exec(fmt.Sprintf("UPDATE bot_settings SET %s = ? WHERE jid = ?", req.Field), val, req.BotJID)
	}
	json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// ---------- Panel stats ----------
func PanelStatsAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	stats := map[string]int64{"chats": 0, "messages": 0, "contacts": 0, "channels": 0}
	if CRMDB != nil {
		var n int64
		if CRMDB.QueryRow("SELECT COUNT(*) FROM crm_chats").Scan(&n) == nil { stats["chats"] = n }
		if CRMDB.QueryRow("SELECT COUNT(*) FROM crm_messages").Scan(&n) == nil { stats["messages"] = n }
		if CRMDB.QueryRow("SELECT COUNT(*) FROM crm_contacts").Scan(&n) == nil { stats["contacts"] = n }
		if CRMDB.QueryRow("SELECT COUNT(*) FROM panel_channels").Scan(&n) == nil { stats["channels"] = n }
	}
	clientsMutex.RLock()
	stats["bots"] = int64(len(activeClients))
	clientsMutex.RUnlock()
	json.NewEncoder(w).Encode(stats)
}

// ---------- Welcome / Goodbye ----------
func handleGroupJoinLeave(client *whatsmeow.Client, v *events.GroupInfo) {
	var welcomeOn int
	settingsDB.QueryRow("SELECT COALESCE(welcome,0) FROM group_settings WHERE group_jid = ?", v.JID.User).Scan(&welcomeOn)
	if welcomeOn == 0 && len(v.Join) == 0 && len(v.Leave) == 0 {
		return
	}
	// Welcome default ON hai jab tak .welcome off na kiya jaye
	var off int
	settingsDB.QueryRow("SELECT COUNT(*) FROM group_settings WHERE group_jid = ? AND welcome = 0", v.JID.User).Scan(&off)
	var goodbyeOff int
	settingsDB.QueryRow("SELECT COALESCE(MAX(goodbye_off),0) FROM group_settings WHERE group_jid = ?", v.JID.User).Scan(&goodbyeOff)
	groupName := "Group"
	if info, err := client.GetGroupInfo(context.Background(), v.JID); err == nil && info.Name != "" {
		groupName = info.Name
	}
	if off == 0 {
	for _, jid := range v.Join {
		num := jid.ToNonAD().User
		msg := fmt.Sprintf("👋 *Welcome* @%s!\n\n👑 *%s* mein khush amdeed!\n🤖 MA LEGEND Bot\n📢 Channel: https://whatsapp.com/channel/0029VarS46O3QxRtTZO0z60x", num, groupName)
		client.SendMessage(context.Background(), v.JID, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text: proto.String(msg),
				ContextInfo: &waProto.ContextInfo{
					MentionedJID: []string{jid.String()},
				},
			},
		})
	}
	}
	if goodbyeOff == 0 {
	for _, jid := range v.Leave {
		num := jid.ToNonAD().User
		msg := fmt.Sprintf("👋 @%s group chor gaya. Allah Hafiz!", num)
		client.SendMessage(context.Background(), v.JID, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text: proto.String(msg),
				ContextInfo: &waProto.ContextInfo{
					MentionedJID: []string{jid.String()},
				},
			},
		})
	}
	}
}

// .goodbye on/off — left wala message alag se band/chalu
func handleGoodbyeToggle(client *whatsmeow.Client, v *events.Message, args string) {
	args = strings.ToLower(strings.TrimSpace(args))
	if args != "on" && args != "off" {
		replyMessage(client, v, "❌ Usage: `.goodbye on` ya `.goodbye off`")
		return
	}
	offVal := 0
	if args == "off" {
		offVal = 1
	}
	if _, err := settingsDB.Exec("INSERT OR IGNORE INTO group_settings (group_jid) VALUES (?)", v.Info.Chat.User); err != nil {
		replyMessage(client, v, "❌ Database error: "+err.Error())
		return
	}
	if _, err := settingsDB.Exec("UPDATE group_settings SET goodbye_off = ? WHERE group_jid = ?", offVal, v.Info.Chat.User); err != nil {
		replyMessage(client, v, "❌ Database error: "+err.Error())
		return
	}
	react(client, v, "✅")
	replyMessage(client, v, "✅ *Goodbye (left) Message* is now turned *"+strings.ToUpper(args)+"* for this group.")
}

// ---------- Anti-spam (flood) ----------
var spamMu sync.Mutex
var spamTrack = map[string][]int64{}

func checkAntiSpam(client *whatsmeow.Client, v *events.Message) bool {
	if !v.Info.IsGroup || v.Info.IsFromMe {
		return false
	}
	key := v.Info.Chat.String() + ":" + v.Info.Sender.String()
	now := time.Now().Unix()
	spamMu.Lock()
	times := []int64{}
	for _, t := range spamTrack[key] {
		if now-t < 10 {
			times = append(times, t)
		}
	}
	times = append(times, now)
	spamTrack[key] = times
	count := len(times)
	if count >= 6 {
		spamTrack[key] = nil
	}
	spamMu.Unlock()
	if count >= 6 {
		num := v.Info.Sender.ToNonAD().User
		client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
			ExtendedTextMessage: &waProto.ExtendedTextMessage{
				Text: proto.String(fmt.Sprintf("⚠️ @%s spam band karo! Bohat tez messages bhej rahe ho.", num)),
				ContextInfo: &waProto.ContextInfo{
					MentionedJID: []string{v.Info.Sender.String()},
				},
			},
		})
		return true
	}
	return false
}

var _ = strings.TrimSpace
