package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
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
	StartedAt  time.Time
}

var (
	aiMu        sync.Mutex
	aiCallSem   = make(chan struct{}, 3)
	aiCache     = make(map[string]AISession)
	aiEnabled   = make(map[string]bool)
	aiPersona   = make(map[string]string)
	aiHistory   = make(map[string][]AIMessage)
	aiLastReply = make(map[string]time.Time)
	aiDisabledAt = make(map[string]time.Time)
	aiGlobalOffAt time.Time
	aiLoaded    = make(map[string]bool)
	geminiGood  = "" // jo model/version chal jaye wo yaad rakho (fast)
	geminiModels []string // ListModels se mile latest models (cache)
	geminiModelsAt time.Time
	geminiBlocked = make(map[string]time.Time) // quota (429) wale models 1 ghanta skip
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

func saveAIChat(chat string, enabled bool, persona string) error {
	aiMu.Lock()
	aiEnabled[chat], aiPersona[chat], aiLoaded[chat] = enabled, persona, true
	aiMu.Unlock()
	aiTable()
	if CRMDB == nil {
		return fmt.Errorf("database connected nahi hai")
	}
	_, err := CRMDB.Exec("INSERT INTO ai_chat_settings (chat_jid, enabled, persona) VALUES ($1,$2,$3) ON CONFLICT (chat_jid) DO UPDATE SET enabled=$2, persona=$3", chat, enabled, persona)
	return err
}

// DM mein chat kabhi LID aur kabhi asli number se aati hai — dono ko ek hi
// key par rakho, warna .ai on ek key par aur .ai off dusri key par save hoga
// aur AI band hi nahi hoga. Group JID waisi ki waisi rehti hai.
func aiChatKey(client *whatsmeow.Client, v *events.Message) string {
	jid := v.Info.Chat.ToNonAD()
	if jid.Server == types.HiddenUserServer {
		jid = resolveLIDToPN(client, jid)
	}
	return jid.String()
}

// .ai off ke baad AI ke purane jawab ko reply karne par bhi baat jaari na ho,
// is liye us chat ke cached AI sessions saaf kar do aur waqt note kar lo taake
// pehle se chal raha (in-flight) reply bhi ruk jaye.
func clearAIChatCache(chat string) {
	aiMu.Lock()
	for id, sess := range aiCache {
		if sess.ChatJID == chat {
			delete(aiCache, id)
		}
	}
	aiDisabledAt[chat] = time.Now()
	aiMu.Unlock()
}

func saveAIChatOffAll() error {
	aiMu.Lock()
	for k := range aiEnabled {
		aiEnabled[k] = false
	}
	aiCache = make(map[string]AISession)
	aiGlobalOffAt = time.Now()
	aiMu.Unlock()
	aiTable()
	if CRMDB == nil {
		return fmt.Errorf("database connected nahi hai")
	}
	_, err := CRMDB.Exec("UPDATE ai_chat_settings SET enabled=FALSE")
	return err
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
	chat := aiChatKey(client, v)
	q := strings.TrimSpace(query)
	lower := strings.ToLower(q)
	enabled, persona := loadAIChat(chat)

	switch {
	case lower == "off all" || lower == "all off" || lower == "offall":
		if !isOwner {
			replyMessage(client, v, "❌ AI on/off sirf owner kar sakta hai.")
			return
		}
		err := saveAIChatOffAll()
		fmt.Printf("[AI] OFF ALL saveErr=%v\n", err)
		if err != nil {
			replyMessage(client, v, "⚠️ AI sab chats mein is waqt band kar diya hai, lekin database mein save nahi hua — restart ke baad kahin phir ON ho sakta hai.")
		} else {
			replyMessage(client, v, "🤖 *AI Chat sab chats mein OFF!*\nAb sirf `.ai <sawal>` par jawab milega, khud se reply nahi karega.")
		}
		return
	case lower == "on" || lower == "off":
		if !isOwner {
			replyMessage(client, v, "❌ AI on/off sirf owner kar sakta hai.")
			return
		}
		on := lower == "on"
		err := saveAIChat(chat, on, persona)
		fmt.Printf("[AI] chat=%s enabled=%v saveErr=%v\n", chat, on, err)
		if !on {
			clearAIChatCache(chat)
		}
		if err != nil {
			replyMessage(client, v, "⚠️ AI is waqt ke liye band/on kar diya hai, lekin database mein save nahi hua — restart ke baad purani setting wapas aa sakti hai.")
		} else if on {
			replyMessage(client, v, "🤖 *AI Chat ON!*\nAb is chat mein jo bhi message aayega, AI khud reply karega. Band karne ke liye `.ai off`")
		} else {
			replyMessage(client, v, "🤖 *AI Chat OFF!*\nIs chat mein AI khud se reply nahi karega, purane AI jawab ko reply karne par bhi nahi. Sirf `.ai <sawal>` par jawab milega.\nBaaki chats mein bhi band karna hai to `.ai off all` likho.")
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
		if err := saveAIChat(chat, enabled, newPersona); err != nil {
			fmt.Printf("[AI] style save fail chat=%s err=%v\n", chat, err)
		}
		replyMessage(client, v, "✅ *AI Style Set!*\n"+newPersona+"\n\nAb `.ai on` karo ya `.ai <baat>` likho.")
		return
	case lower == "reset":
		if !isOwner {
			replyMessage(client, v, "❌ AI reset sirf owner kar sakta hai.")
			return
		}
		if err := saveAIChat(chat, enabled, ""); err != nil {
			fmt.Printf("[AI] reset save fail chat=%s err=%v\n", chat, err)
		}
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
		SenderID: v.Info.Sender.User, ChatJID: chat, HistoryKey: historyKey, StartedAt: time.Now(),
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
	chat := aiChatKey(client, v)

	// AI ke purane jawab ko reply kiya hai to wohi baat jaari rakho
	// (.ai off par cache saaf ho jata hai, is liye off ke baad ye nahi chalega)
	if ext := v.Message.GetExtendedTextMessage(); ext != nil && ext.GetContextInfo() != nil {
		qID := ext.GetContextInfo().GetStanzaID()
		aiMu.Lock()
		session, ok := aiCache[qID]
		aiMu.Unlock()
		if ok && qID != "" {
			session.StartedAt = time.Now()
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
		SenderID: v.Info.Sender.User, ChatJID: chat, HistoryKey: historyKey, SilentError: true, StartedAt: time.Now(),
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
	session.StartedAt = time.Now()
	session.Messages = append(session.Messages, AIMessage{Role: "user", Content: bodyClean})
	go processAndSendAI(client, v, session)
	return true
}

func processAndSendAI(client *whatsmeow.Client, v *events.Message, session AISession) {
	// Ek waqt mein ek hi AI call — burst se free limit jaldi khatam hoti thi
	if session.SilentError {
		select {
		case aiCallSem <- struct{}{}:
		default:
			return // AI busy hai, group mein error spam nahi bhejna
		}
	} else {
		aiCallSem <- struct{}{}
	}
	defer func() { <-aiCallSem }()

	if session.SilentError {
		if enabled, _ := loadAIChat(session.ChatJID); !enabled {
			fmt.Printf("[AI] off chat ka reply roka chat=%s\n", session.ChatJID)
			return
		}
	}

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
	// .ai off ke baad pehle se chal raha reply bhi na jaye
	aiMu.Lock()
	disabledAt := aiDisabledAt[session.ChatJID]
	globalOffAt := aiGlobalOffAt
	aiMu.Unlock()
	if !session.StartedAt.IsZero() && (disabledAt.After(session.StartedAt) || globalOffAt.After(session.StartedAt)) {
		fmt.Printf("[AI] off ke baad purana reply roka chat=%s\n", session.ChatJID)
		return
	}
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
		if len(hist) > 8 {
			hist = hist[len(hist)-8:]
		}
		aiHistory[session.HistoryKey] = hist
	}
	aiMu.Unlock()
	react(client, v, "✅")
}

// Fast reply: sab providers ek saath race karte hain, jo pehle jawab de wahi bhej do
func askAI(messages []AIMessage) (string, error) {
	type result struct {
		text string
		err  error
		name string
	}
	results := make(chan result, 4)
	providers := 0
	run := func(name string, fn func() (string, error)) {
		providers++
		go func() {
			r, err := fn()
			if err == nil && !validAIReply(r) {
				err = fmt.Errorf("invalid reply")
			}
			if err != nil {
				fmt.Printf("⚠️ [AI] %s fail: %v\n", name, err)
			}
			results <- result{r, err, name}
		}()
	}
	if key := firstEnv("GEMINI_API_KEY", "GOOGLE_API_KEY"); key != "" {
		run("gemini", func() (string, error) { return geminiAI(key, messages) })
	}
	if key := os.Getenv("GROQ_API_KEY"); key != "" {
		run("groq", func() (string, error) {
			return openAIStyle("https://api.groq.com/openai/v1/chat/completions", key, "llama-3.1-8b-instant", messages)
		})
	}
	if key := os.Getenv("OPENROUTER_API_KEY"); key != "" {
		run("openrouter", func() (string, error) {
			return openAIStyle("https://openrouter.ai/api/v1/chat/completions", key, "meta-llama/llama-3.3-70b-instruct:free", messages)
		})
	}
	// Free wala bhi race mein, taake key wala slow ho to ye pehle de de
	run("pollinations", func() (string, error) {
		time.Sleep(1200 * time.Millisecond)
		return openAIStyle("https://text.pollinations.ai/openai", "", "openai", messages)
	})

	var lastErr error
	timeout := time.After(30 * time.Second)
	for i := 0; i < providers; i++ {
		select {
		case r := <-results:
			if r.err == nil && strings.TrimSpace(r.text) != "" {
				return r.text, nil
			}
			lastErr = r.err
		case <-timeout:
			return "", fmt.Errorf("AI timeout 30s")
		}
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
		"model": model, "messages": messages, "temperature": 0.85, "max_tokens": 350,
	})
	req, _ := http.NewRequest("POST", endpoint, bytes.NewBuffer(payload))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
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


// Google se khud poochho is key par sab se latest konsa model available hai
func geminiLatestModels(key string) []string {
	aiMu.Lock()
	if len(geminiModels) > 0 && time.Since(geminiModelsAt) < time.Hour {
		out := append([]string{}, geminiModels...)
		aiMu.Unlock()
		return out
	}
	aiMu.Unlock()
	req, _ := http.NewRequest("GET", "https://generativelanguage.googleapis.com/v1beta/models?pageSize=200", nil)
	req.Header.Set("x-goog-api-key", key)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		fmt.Printf("⚠️ [AI] ListModels status %d\n", resp.StatusCode)
		return nil
	}
	var out struct {
		Models []struct {
			Name                       string   `json:"name"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil
	}
	flash, other := []string{}, []string{}
	for _, m := range out.Models {
		name := strings.TrimPrefix(m.Name, "models/")
		ok := false
		for _, meth := range m.SupportedGenerationMethods {
			if meth == "generateContent" {
				ok = true
			}
		}
		if !ok {
			continue
		}
		low := strings.ToLower(name)
		skip := false
		for _, bad := range []string{"embedding", "image", "tts", "live", "audio", "vision", "aqa", "imagen", "veo", "learnlm"} {
			if strings.Contains(low, bad) {
				skip = true
			}
		}
		if skip || !strings.HasPrefix(low, "gemini") {
			continue
		}
		if strings.Contains(low, "flash") {
			flash = append(flash, name)
		} else {
			other = append(other, name)
		}
	}
	// Latest pehle: sab se bara version number pehle (3.8 > 3.7 > 2.5 > omni-1.2)
	versionScore := func(name string) float64 {
		num := ""
		for _, c := range name {
			if (c >= '0' && c <= '9') || c == '.' {
				num += string(c)
			} else if num != "" {
				break
			}
		}
		var v float64
		fmt.Sscanf(num, "%f", &v)
		if strings.Contains(name, "lite") {
			v -= 0.01
		}
		if strings.Contains(name, "preview") || strings.Contains(name, "exp") {
			v -= 0.02
		}
		return v
	}
	sortModels := func(list []string) {
		for i := 0; i < len(list); i++ {
			for j := i + 1; j < len(list); j++ {
				if versionScore(list[j]) > versionScore(list[i]) {
					list[i], list[j] = list[j], list[i]
				}
			}
		}
	}
	sortModels(flash)
	sortModels(other)
	models := append(flash, other...)
	if len(models) > 8 {
		models = models[:8]
	}
	fmt.Printf("🤖 [AI] Gemini available models (latest pehle): %s\n", strings.Join(models, ", "))
	aiMu.Lock()
	geminiModels, geminiModelsAt = models, time.Now()
	aiMu.Unlock()
	return models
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
	buildPayload := func(model string) []byte {
		gen := map[string]interface{}{"maxOutputTokens": 350, "temperature": 0.85}
		if strings.Contains(model, "2.5") {
			gen["thinkingConfig"] = map[string]interface{}{"thinkingBudget": 0}
		} else if strings.Contains(model, "gemini-3") {
			// New models default zyada sochte hain, reply slow ho jata hai
			gen["thinkingConfig"] = map[string]interface{}{"thinkingLevel": "minimal"}
		}
		payloadMap := map[string]interface{}{"contents": contents, "generationConfig": gen}
		if system != "" {
			payloadMap["systemInstruction"] = map[string]interface{}{"parts": []map[string]string{{"text": system}}}
		}
		b, _ := json.Marshal(payloadMap)
		return b
	}
	type target struct{ version, model string }
	targets := []target{}
	aiMu.Lock()
	good := geminiGood
	aiMu.Unlock()
	if good != "" {
		parts := strings.SplitN(good, "/", 2)
		targets = append(targets, target{parts[0], parts[1]})
	}
	for _, m := range geminiLatestModels(key) {
		if good != "v1beta/"+m {
			targets = append(targets, target{"v1beta", m})
		}
	}
	for _, t := range []target{
		{"v1beta", "gemini-2.5-flash"},
		{"v1beta", "gemini-2.0-flash"},
		{"v1beta", "gemini-flash-latest"},
		{"v1beta", "gemini-2.5-flash-lite"},
		{"v1", "gemini-2.5-flash"},
		{"v1", "gemini-2.0-flash"},
		{"v1beta", "gemini-1.5-flash"},
	} {
		if good != t.version+"/"+t.model {
			targets = append(targets, t)
		}
	}
	// Quota khatam (429) wale models ko 1 ghanta try hi na karo — reply fast rahega
	aiMu.Lock()
	filtered := []target{}
	for _, t := range targets {
		if until, bad := geminiBlocked[t.model]; bad && time.Now().Before(until) && t.version+"/"+t.model != good {
			continue
		}
		filtered = append(filtered, t)
	}
	aiMu.Unlock()
	if len(filtered) > 0 {
		targets = filtered
	}
	var lastErr error
	for _, t := range targets {
		endpoint := "https://generativelanguage.googleapis.com/" + t.version + "/models/" + t.model + ":generateContent"
		req, _ := http.NewRequest("POST", endpoint, bytes.NewBuffer(buildPayload(t.model)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", key)
		tryStart := time.Now()
		resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			lastErr = err
			fmt.Printf("⚠️ [AI] gemini try fail %s/%s err %v (%s)\n", t.version, t.model, err, time.Since(tryStart).Round(time.Millisecond))
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			flat := strings.Join(strings.Fields(string(body)), " ")
			lastErr = fmt.Errorf("gemini %s/%s status %d: %.300s", t.version, t.model, resp.StatusCode, flat)
			fmt.Printf("⚠️ [AI] gemini try fail %s/%s status %d: %.200s\n", t.version, t.model, resp.StatusCode, flat)
			if resp.StatusCode == 429 {
				aiMu.Lock()
				geminiBlocked[t.model] = time.Now().Add(time.Hour)
				aiMu.Unlock()
			}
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
				aiMu.Lock()
				geminiGood = t.version + "/" + t.model
				aiMu.Unlock()
				return text, nil
			}
		}
		lastErr = fmt.Errorf("gemini %s/%s empty", t.version, t.model)
		fmt.Printf("⚠️ [AI] gemini try empty %s/%s (%s) body=%.200s\n", t.version, t.model, time.Since(tryStart).Round(time.Millisecond), strings.Join(strings.Fields(string(body)), " "))
	}
	return "", lastErr
}

// Deploy ke baad khud test karke log mein batao AI chal raha hai ya nahi
func init() {
	go func() {
		time.Sleep(8 * time.Second)
		msgs := []AIMessage{
			{Role: "system", Content: "Tumhara naam MA LEGEND hai."},
			{Role: "user", Content: "Sirf ek line mein bolo: tumhara naam kya hai?"},
		}
		var r string
		var err error
		if key := firstEnv("GEMINI_API_KEY", "GOOGLE_API_KEY"); key != "" {
			r, err = geminiAI(key, msgs)
		} else {
			r, err = askAI(msgs)
		}
		if err != nil {
			fmt.Printf("❌ [AI-SELFTEST] fail: %v\n", err)
		} else {
			aiMu.Lock()
			model := geminiGood
			aiMu.Unlock()
			fmt.Printf("✅ [AI-SELFTEST] ok model=%s jawab: %.120s\n", model, strings.Join(strings.Fields(r), " "))
		}
	}()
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
