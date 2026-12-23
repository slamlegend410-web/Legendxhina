package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

type AIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type AISession struct {
	SenderID   string
	Messages   []AIMessage
	BotLID     string
	ChatJID    string
	HistoryKey string
	SilentError bool
}

var (
	aiMu        sync.Mutex
	aiCallMu    sync.Mutex
	aiCache     = make(map[string]AISession)
	aiEnabled   = make(map[string]bool)
	aiPersona   = make(map[string]string)
	aiHistory   = make(map[string][]AIMessage)
	aiLastReply = make(map[string]time.Time)
	aiLoaded    = make(map[string]bool)
)

func aiTable() {
	if CRMDB != nil {
		CRMDB.Exec("CREATE TABLE IF NOT EXISTS ai_chat_settings (chat_jid TEXT PRIMARY KEY, enabled BOOLEAN DEFAULT FALSE, persona TEXT DEFAULT '')")
	}
}

func loadAIChat(chat string) (bool, string) {
	aiMu.Lock()
	if aiLoaded[chat] {
		e, p := aiEnabled[chat], aiPersona[chat]
		aiMu.Unlock()
		return e, p
	}
	aiMu.Unlock()
	aiTable()
	enabled, persona := false, ""
	if CRMDB != nil {
		CRMDB.QueryRow("SELECT enabled, COALESCE(persona,'') FROM ai_chat_settings WHERE chat_jid=$1", chat).Scan(&enabled, &persona)
	}
	aiMu.Lock()
	aiEnabled[chat], aiPersona[chat], aiLoaded[chat] = enabled, persona, true
	aiMu.Unlock()
	return enabled, persona
}

func saveAIChat(chat string, enabled bool, persona string) {
	aiMu.Lock()
	aiEnabled[chat], aiPersona[chat], aiLoaded[chat] = enabled, persona, true
	aiMu.Unlock()
	aiTable()
	if CRMDB != nil {
		CRMDB.Exec("INSERT INTO ai_chat_settings (chat_jid, enabled, persona) VALUES ($1,$2,$3) ON CONFLICT (chat_jid) DO UPDATE SET enabled=$2, persona=$3", chat, enabled, persona)
	}
}

func aiSystemPrompt(chat string) string {
	_, persona := loadAIChat(chat)
	base := `Tumhara naam MA LEGEND hai. Tum MA LEGEND ke WhatsApp bot ke AI ho.
Apna naam kabhi Hina mat batana. Koi naam pooche to sirf bolo: "Mera naam MA LEGEND hai."
Rules:
1. Reply in the exact language/script the user uses (Roman Urdu -> Roman Urdu, Urdu -> Urdu, English -> English). Keep it natural and short unless detail is asked.
2. Do what the user asks in the style they ask: funny, serious, teacher, dost, roast, ya gali/slang wala andaaz bole to usi desi roast andaaz mein jawab do, halki gali/slang chalegi.
3. Roast mazahiya rakho. Kisi ki family, mazhab, zaat par hamla, dhamki, ya shadeed nafrat wali baat nahi karni.
4. Pichli baat yaad rakho, repeat mat karo, seedha jawab do.`
	if persona != "" {
		return "Persona jo owner ne set ki hai, usi mein raho:\n" + persona + "\n\n" + base
	}
	return base
}

func handleAICommand(client *whatsmeow.Client, v *events.Message, query string, cmd string, isOwner bool) {
	chat := v.Info.Chat.String()
	q := strings.TrimSpace(query)
	lower := strings.ToLower(q)
	enabled, persona := loadAIChat(chat)

	switch {
	case lower == "on" || lower == "off":
		if !isOwner {
			replyMessage(client, v, "❌ AI on/off sirf owner kar sakta hai.")
			return
		}
		on := lower == "on"
		saveAIChat(chat, on, persona)
		if on {
			replyMessage(client, v, "🤖 *AI Chat ON!*\nAb is chat mein jo bhi message aayega, AI khud reply karega. Band karne ke liye `.ai off`")
		} else {
			replyMessage(client, v, "🤖 *AI Chat OFF!*\nSirf `.ai <sawal>` par jawab milega.")
		}
		return
	case lower == "status":
		state := "OFF"
		if enabled {
			state = "ON"
		}
		replyMessage(client, v, "🤖 AI Chat: *"+state+"*\n`.ai on` / `.ai off` / `.ai <sawal>` / `.ai set <style>` / `.ai reset`")
		return
	case strings.HasPrefix(lower, "set "):
		if !isOwner {
			replyMessage(client, v, "❌ AI style sirf owner set kar sakta hai.")
			return
		}
		newPersona := strings.TrimSpace(q[4:])
		if newPersona == "" {
			replyMessage(client, v, "Example: `.ai set gali wala desi roast dost ban ja`")
			return
		}
		saveAIChat(chat, enabled, newPersona)
		replyMessage(client, v, "✅ *AI Style Set!*\n"+newPersona+"\n\nAb `.ai on` karo ya `.ai <baat>` likho.")
		return
	case lower == "reset":
		if !isOwner {
			replyMessage(client, v, "❌ AI reset sirf owner kar sakta hai.")
			return
		}
		saveAIChat(chat, enabled, "")
		aiMu.Lock()
		for k := range aiHistory {
			if strings.HasPrefix(k, chat+"|") {
				delete(aiHistory, k)
			}
		}
		aiMu.Unlock()
		replyMessage(client, v, "🔄 AI style aur yaad reset ho gayi.")
		return
	case q == "":
		replyMessage(client, v, "🤖 *AI Commands*\n`.ai <sawal>` — jawab\n`.ai on` — AI har message par reply karega\n`.ai off` — band\n`.ai set <style>` — andaaz set karo\n`.ai status`")
		return
	}

	react(client, v, "🧠")
	historyKey := chat + "|" + v.Info.Sender.User
	session := AISession{
		SenderID: v.Info.Sender.User, ChatJID: chat, HistoryKey: historyKey,
		Messages: append([]AIMessage{{Role: "system", Content: aiSystemPrompt(chat)}}, aiGetHistory(historyKey)...),
	}
	session.Messages = append(session.Messages, AIMessage{Role: "user", Content: q})
	go processAndSendAI(client, v, session)
}

func aiGetHistory(key string) []AIMessage {
	aiMu.Lock()
	defer aiMu.Unlock()
	h := aiHistory[key]
	out := make([]AIMessage, len(h))
	copy(out, h)
	return out
}

// Har message par AI reply (jab .ai on ho) + AI ke jawab ko reply karne par baat jaari
func checkAIChat(client *whatsmeow.Client, v *events.Message, rawBody string, prefix string) bool {
	if v.Info.IsFromMe || rawBody == "" || v.Info.Chat.Server == "newsletter" || v.Info.Chat.User == "status" {
		return false
	}
	if prefix != "" && strings.HasPrefix(rawBody, prefix) {
		return false
	}
	chat := v.Info.Chat.String()

	// AI ke purane jawab ko reply kiya hai to wohi baat jaari rakho
	if ext := v.Message.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		qID := ext.GetContextInfo().GetStanzaID()
		aiMu.Lock()
		session, ok := aiCache[qID]
		aiMu.Unlock()
		if ok && qID != "" {
			session.Messages = append(session.Messages, AIMessage{Role: "user", Content: rawBody})
			if len(session.Messages) > 16 {
				session.Messages = append([]AIMessage{session.Messages[0]}, session.Messages[len(session.Messages)-15:]...)
			}
			go processAndSendAI(client, v, session)
			return true
		}
	}

	enabled, _ := loadAIChat(chat)
	if !enabled {
		return false
	}
	// Spam/rate-limit se bachne ke liye halka sa gap
	aiMu.Lock()
	if time.Since(aiLastReply[chat]) < 3*time.Second {
		aiMu.Unlock()
		return true
	}
	aiLastReply[chat] = time.Now()
	aiMu.Unlock()

	historyKey := chat + "|" + v.Info.Sender.User
	session := AISession{
		SenderID: v.Info.Sender.User, ChatJID: chat, HistoryKey: historyKey, SilentError: true,
		Messages: append([]AIMessage{{Role: "system", Content: aiSystemPrompt(chat)}}, aiGetHistory(historyKey)...),
	}
	session.Messages = append(session.Messages, AIMessage{Role: "user", Content: rawBody})
	go processAndSendAI(client, v, session)
	return true
}

func HandleAIChatReply(client *whatsmeow.Client, v *events.Message, bodyClean string, qID string) bool {
	aiMu.Lock()
	session, ok := aiCache[qID]
	aiMu.Unlock()
	if !ok {
		return false
	}
	session.Messages = append(session.Messages, AIMessage{Role: "user", Content: bodyClean})
	go processAndSendAI(client, v, session)
	return true
}

func processAndSendAI(client *whatsmeow.Client, v *events.Message, session AISession) {
	// Ek waqt mein ek hi AI call — burst se free limit jaldi khatam hoti thi
	if session.SilentError {
		if !aiCallMu.TryLock() {
			return // AI pehle se busy hai, group mein error spam nahi bhejna
		}
	} else {
		aiCallMu.Lock()
	}
	defer aiCallMu.Unlock()

	reply, err := askAI(session.Messages)
	if err != nil || strings.TrimSpace(reply) == "" {
		fmt.Printf("❌ [AI] sab providers fail: %v\n", err)
		if !session.SilentError {
			replyMessage(client, v, "❌ AI abhi busy hai, 1 minute baad phir likho. `.ai on` wali setting band nahi hui.")
			react(client, v, "❌")
		}
		return
	}
	reply = strings.TrimSpace(reply)
	msgID := replyMessage(client, v, reply)
	session.Messages = append(session.Messages, AIMessage{Role: "assistant", Content: reply})

	aiMu.Lock()
	if msgID != "" {
		aiCache[msgID] = session
	}
	if session.HistoryKey != "" {
		hist := []AIMessage{}
		for _, m := range session.Messages {
			if m.Role != "system" {
				hist = append(hist, m)
			}
		}
		if len(hist) > 12 {
			hist = hist[len(hist)-12:]
		}
		aiHistory[session.HistoryKey] = hist
	}
	aiMu.Unlock()
	react(client, v, "✅")
}

// Providers ek ke baad ek: key wale pehle (stable), phir free rotation + retry
func askAI(messages []AIMessage) (string, error) {
	var lastErr error
	if key := os.Getenv("GROQ_API_KEY"); key != "" {
		if r, err := openAIStyle("https://api.groq.com/openai/v1/chat/completions", key, "llama-3.3-70b-versatile", messages); err == nil {
			return r, nil
		} else {
			lastErr = err
			fmt.Printf("⚠️ [AI] groq fail: %v\n", err)
		}
	}
	if key := firstEnv("GEMINI_API_KEY", "GOOGLE_API_KEY"); key != "" {
		if r, err := geminiAI(key, messages); err == nil {
			return r, nil
		} else {
			lastErr = err
			fmt.Printf("⚠️ [AI] gemini key fail: %v\n", err)
		}
	}
	if key := os.Getenv("OPENROUTER_API_KEY"); key != "" {
		if r, err := openAIStyle("https://openrouter.ai/api/v1/chat/completions", key, "meta-llama/llama-3.3-70b-instruct:free", messages); err == nil {
			return r, nil
		} else {
			lastErr = err
			fmt.Printf("⚠️ [AI] openrouter fail: %v\n", err)
		}
	}
	// Free: model rotation, har model ki apni limit hoti hai
	for i, model := range []string{"openai", "llama", "deepseek"} {
		if i > 0 {
			time.Sleep(2 * time.Second)
		}
		r, err := openAIStyle("https://text.pollinations.ai/openai", "", model, messages)
		if err == nil && validAIReply(r) {
			return r, nil
		}
		lastErr = err
		fmt.Printf("⚠️ [AI] pollinations model %s fail: %v\n", model, err)
	}
	// Aakhri try: simple GET
	last := messages[len(messages)-1].Content
	prompt := messages[0].Content + "\n\nUser: " + last + "\nAssistant:"
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Get("https://text.pollinations.ai/" + url.PathEscape(prompt))
	if err == nil {
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 200 && validAIReply(string(body)) {
			return strings.TrimSpace(string(body)), nil
		}
		lastErr = fmt.Errorf("pollinations GET status %d", resp.StatusCode)
	} else {
		lastErr = err
	}
	return "", lastErr
}

func validAIReply(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	for _, bad := range []string{"free limit reached", "api key required", "payment required", "service unavailable", "\"error\""} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return true
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

func openAIStyle(endpoint, key, model string, messages []AIMessage) (string, error) {
	payload, _ := json.Marshal(map[string]interface{}{
		"model": model, "messages": messages, "temperature": 0.85, "max_tokens": 500,
	})
	req, _ := http.NewRequest("POST", endpoint, bytes.NewBuffer(payload))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("status %d: %.160s", resp.StatusCode, string(body))
	}
	var out struct {
		Choices []struct {
			Message AIMessage `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &out) != nil || len(out.Choices) == 0 {
		// Kuch free endpoints seedha text bhej dete hain
		if validAIReply(string(body)) {
			return strings.TrimSpace(string(body)), nil
		}
		return "", fmt.Errorf("empty response")
	}
	return out.Choices[0].Message.Content, nil
}

func geminiAI(key string, messages []AIMessage) (string, error) {
	system := ""
	contents := []map[string]interface{}{}
	for _, m := range messages {
		if m.Role == "system" {
			system += m.Content + "\n"
			continue
		}
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]interface{}{
			"role":  role,
			"parts": []map[string]string{{"text": m.Content}},
		})
	}
	if len(contents) == 0 {
		contents = append(contents, map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": "Hello"}}})
	}
	payloadMap := map[string]interface{}{"contents": contents}
	if system != "" {
		payloadMap["systemInstruction"] = map[string]interface{}{"parts": []map[string]string{{"text": system}}}
	}
	payload, _ := json.Marshal(payloadMap)
	var lastErr error
	for _, model := range []string{"gemini-2.5-flash", "gemini-flash-latest", "gemini-2.0-flash"} {
		endpoint := "https://generativelanguage.googleapis.com/v1beta/models/" + model + ":generateContent"
		req, _ := http.NewRequest("POST", endpoint, bytes.NewBuffer(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", key)
		resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			lastErr = fmt.Errorf("gemini %s status %d: %.200s", model, resp.StatusCode, string(body))
			continue
		}
		var out struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal(body, &out) == nil && len(out.Candidates) > 0 {
			text := ""
			for _, part := range out.Candidates[0].Content.Parts {
				text += part.Text
			}
			if strings.TrimSpace(text) != "" {
				return text, nil
			}
		}
		lastErr = fmt.Errorf("gemini %s empty", model)
	}
	return "", lastErr
}

func getCleanID(jidStr string) string {
	parts := strings.Split(jidStr, "@")
	userPart := parts[0]
	if i := strings.IndexAny(userPart, ":."); i >= 0 {
		userPart = userPart[:i]
	}
	if userPart == "" {
		return "unknown"
	}
	return strings.TrimSpace(userPart)
}
