package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

var settingsDB *sql.DB

type BotSettings struct {
	Prefix          string
	Mode            string
	UptimeStart     int64
	AlwaysOnline    bool
	AutoRead        bool
	AutoReact       bool
	AutoStatus      bool
	StatusReact     bool
	PrivateAntiDelete bool
	AntiVV            bool
	AntiDM            bool
	AntiCall          bool
	AntiDelete        bool
	AntiChat          bool
}

func initSettingsDB() {
	var err error
	// فارن کیز (Foreign Keys) کے ساتھ ڈیٹا بیس اوپن کریں
	settingsDB, err = sql.Open("sqlite3", "file:./data/settings.db?_foreign_keys=on")
	if err != nil {
		log.Fatal("❌ Settings DB Error:", err)
	}

	// 1. سب سے پہلے بیسک ٹیبل بنائیں (صرف بنیادی کالمز کے ساتھ)
	createTableQuery := `
	CREATE TABLE IF NOT EXISTS bot_settings (
		jid TEXT PRIMARY KEY,
		prefix TEXT DEFAULT '.',
		mode TEXT DEFAULT 'public',
		uptime_start INTEGER
	);`
	settingsDB.Exec(createTableQuery)

	// 🛠️ SMART MIGRATION HELPER (یہ چیک کرے گا کہ کالم ہے یا نہیں)
	addColumnSafe := func(tableName, colName, colDef string) {
		query := fmt.Sprintf("SELECT COUNT(*) FROM pragma_table_info('%s') WHERE name='%s'", tableName, colName)
		var count int
		err := settingsDB.QueryRow(query).Scan(&count)
		// اگر کالم موجود نہیں ہے (count == 0)، تبھی ALTER ٹیبل چلائے گا
		if err == nil && count == 0 {
			alterQuery := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", tableName, colName, colDef)
			settingsDB.Exec(alterQuery)
			fmt.Printf("🔄 DB Migration: Added '%s' to '%s'\n", colName, tableName)
		}
	}

	// 2. اب اپنے سارے ایکسٹرا اور نئے فیچرز یہاں ایڈ کریں (یہ پرانے ڈیٹا بیس کو کریش نہیں ہونے دے گا)
	addColumnSafe("bot_settings", "always_online", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "auto_read", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "auto_react", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "auto_status", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "status_react", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "private_antidelete", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "anti_vv", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "anti_dm", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "anti_call", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "anti_delete", "BOOLEAN DEFAULT 0")
	addColumnSafe("bot_settings", "anti_chat", "BOOLEAN DEFAULT 0")

	// 3. اینٹی ڈیلیٹ کے لیے میسج کیش ٹیبل
	createCacheQuery := `
	CREATE TABLE IF NOT EXISTS message_cache (
		msg_id TEXT PRIMARY KEY,
		sender_jid TEXT,
		msg_content BLOB,
		timestamp INTEGER
	);`
	settingsDB.Exec(createCacheQuery)

// 5. گروپ سیٹنگز کے لیے نیا ٹیبل (صرف ان گروپس کا ڈیٹا جن میں سیٹنگز آن ہیں)
	createGroupTableQuery := `
	CREATE TABLE IF NOT EXISTS group_settings (
		bot_jid TEXT,
		chat_jid TEXT,
		anti_delete BOOLEAN DEFAULT 0,
		anti_vv BOOLEAN DEFAULT 0,
		PRIMARY KEY (bot_jid, chat_jid)
	);`
	settingsDB.Exec(createGroupTableQuery)
	// group.go wale columns bhi isi table mein (schema conflict fix:
	// pehle group_jid/antilink/welcome columns thay hi nahi, toggle silent fail hota tha)
	addColumnSafe("group_settings", "group_jid", "TEXT")
	addColumnSafe("group_settings", "antilink", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "antipic", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "antivideo", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "antisticker", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "antistatus", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "antibot", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "welcome", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "goodbye_off", "BOOLEAN DEFAULT 0")
	addColumnSafe("group_settings", "antidelete", "BOOLEAN DEFAULT 0")

	// 4. آٹو کلین اپ (24 گھنٹے پرانے میسجز ڈیلیٹ کرنے کے لیے)
	go func() {
		for {
			time.Sleep(1 * time.Hour)
			oneDayAgo := time.Now().Unix() - (24 * 60 * 60)
			settingsDB.Exec("DELETE FROM message_cache WHERE timestamp < ?", oneDayAgo)
		}
	}()
	
	restoreSettingsBackup()
	go settingsBackupLoop()
	fmt.Println("✅ Database Initialized & Migrated Safely!")
}



// Settings ko Postgres mein backup karo taake redeploy par reset na hon
func settingsBackupLoop() {
	for {
		time.Sleep(30 * time.Second)
		if CRMDB == nil || settingsDB == nil {
			continue
		}
		CRMDB.Exec("CREATE TABLE IF NOT EXISTS settings_backup (id INT PRIMARY KEY, data TEXT, updated_at BIGINT)")
		dump := map[string][]map[string]interface{}{}
		for _, table := range []string{"bot_settings", "group_settings", "personal_log_settings"} {
			rows, err := settingsDB.Query("SELECT * FROM " + table)
			if err != nil {
				continue
			}
			cols, _ := rows.Columns()
			for rows.Next() {
				vals := make([]interface{}, len(cols))
				ptrs := make([]interface{}, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if rows.Scan(ptrs...) != nil {
					continue
				}
				row := map[string]interface{}{}
				for i, c := range cols {
					if b, ok := vals[i].([]byte); ok {
						row[c] = string(b)
					} else {
						row[c] = vals[i]
					}
				}
				dump[table] = append(dump[table], row)
			}
			rows.Close()
		}
		data, _ := json.Marshal(dump)
		CRMDB.Exec("INSERT INTO settings_backup (id, data, updated_at) VALUES (1, $1, $2) ON CONFLICT (id) DO UPDATE SET data = $1, updated_at = $2", string(data), time.Now().Unix())
	}
}

func restoreSettingsBackup() {
	if CRMDB == nil || settingsDB == nil {
		return
	}
	CRMDB.Exec("CREATE TABLE IF NOT EXISTS settings_backup (id INT PRIMARY KEY, data TEXT, updated_at BIGINT)")
	var data string
	if err := CRMDB.QueryRow("SELECT data FROM settings_backup WHERE id = 1").Scan(&data); err != nil || data == "" {
		return
	}
	var dump map[string][]map[string]interface{}
	if json.Unmarshal([]byte(data), &dump) != nil {
		return
	}
	for table, rows := range dump {
		for _, row := range rows {
			cols := []string{}
			placeholders := []string{}
			args := []interface{}{}
			for c, val := range row {
				cols = append(cols, c)
				placeholders = append(placeholders, "?")
				args = append(args, val)
			}
			query := fmt.Sprintf("INSERT OR REPLACE INTO %s (%s) VALUES (%s)", table, strings.Join(cols, ","), strings.Join(placeholders, ","))
			settingsDB.Exec(query, args...)
		}
	}
	fmt.Println("✅ Settings Postgres backup se restore ho gayi (permanent)")
}

type GroupSettings struct {
	AntiDelete bool
	AntiVV     bool
}

func getGroupSettings(botJID string, chatJID string) GroupSettings {
	var settings GroupSettings
	err := settingsDB.QueryRow("SELECT anti_delete, anti_vv FROM group_settings WHERE bot_jid = ? AND chat_jid = ?", botJID, chatJID).Scan(&settings.AntiDelete, &settings.AntiVV)
	
	// اگر اس گروپ کی کوئی سیٹنگ نہیں ہے تو نیا ریکارڈ بنا دیں (ڈیفالٹ 0/Off کے ساتھ)
	if err == sql.ErrNoRows {
		settingsDB.Exec("INSERT INTO group_settings (bot_jid, chat_jid) VALUES (?, ?)", botJID, chatJID)
		return GroupSettings{}
	}
	return settings
}

func getBotSettings(client *whatsmeow.Client) BotSettings {
	cleanJID := client.Store.ID.ToNonAD().User

	var settings BotSettings
	
	// 🌟 FIX: SELECT کیوری میں anti_chat کا اضافہ کر دیا گیا ہے
	err := settingsDB.QueryRow("SELECT COALESCE(prefix,'.'), COALESCE(mode,'public'), COALESCE(uptime_start,0), COALESCE(always_online,0), COALESCE(auto_read,0), COALESCE(auto_react,0), COALESCE(auto_status,0), COALESCE(status_react,0), COALESCE(private_antidelete,0), COALESCE(anti_vv,0), COALESCE(anti_dm,0), COALESCE(anti_chat,0), COALESCE(anti_call,0) FROM bot_settings WHERE jid = ?", cleanJID).Scan(
		&settings.Prefix, 
		&settings.Mode, 
		&settings.UptimeStart, 
		&settings.AlwaysOnline, 
		&settings.AutoRead, 
		&settings.AutoReact, 
		&settings.AutoStatus, 
		&settings.StatusReact, 
		&settings.PrivateAntiDelete,
		&settings.AntiVV,
		&settings.AntiDM,
		&settings.AntiChat,
		&settings.AntiCall,
	)
	
	if settings.Prefix == "" {
		settings.Prefix = "."
	}
	if settings.Mode == "" {
		settings.Mode = "public"
	}
	if err == sql.ErrNoRows {
		now := time.Now().Unix()
		// اگر نیا یوزر ہے تو ڈیفالٹ سیٹنگز انسرٹ کریں
		var inheritMode string
		settingsDB.QueryRow("SELECT COALESCE(mode,'public') FROM bot_settings LIMIT 1").Scan(&inheritMode)
		if inheritMode == "" {
			inheritMode = "public"
		}
		settingsDB.Exec("INSERT INTO bot_settings (jid, uptime_start, mode) VALUES (?, ?, ?)", cleanJID, now, inheritMode)
		return BotSettings{Prefix: ".", Mode: inheritMode, UptimeStart: now}
	}
	
	return settings
}

// 👑 OWNER CHECKER FUNCTION
// ==========================================
// 👑 DYNAMIC OWNER CHECK (Messages)
// ==========================================
// نمبر کو کلین کرنے کا فنکشن (صرف ہندسے رکھے گا، باقی سب ریموو کر دے گا)
func cleanNumber(s string) string {
	var result strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			result.WriteByte(s[i])
		}
	}
	return result.String()
}

// Sender ki saari mumkin IDs: asal number, hidden LID, SenderAlt,
// aur LID se resolve hua asal number. Group mein WhatsApp aksar sirf
// LID bhejta hai — sirf ek ID match karne se owner pehchana nahi jata
// aur private/admin mode mein har group command chup chaap ruk jati hai.
func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

func senderCandidateIDs(client *whatsmeow.Client, v *events.Message) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		id = cleanNumber(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(v.Info.Sender.ToNonAD().User)
	if !v.Info.SenderAlt.IsEmpty() {
		add(v.Info.SenderAlt.ToNonAD().User)
		add(resolveLIDToPN(client, v.Info.SenderAlt.ToNonAD()).User)
	}
	add(resolveLIDToPN(client, v.Info.Sender.ToNonAD()).User)
	return out
}

func isOwner(client *whatsmeow.Client, v *events.Message) bool {
	ownerNumbers := []string{
		"258282891518031",
		"923181391319",
		"923427735164",
		"22626223300779",
	}
	candidates := senderCandidateIDs(client, v)
	// Bot ka apna number / apni LID bhi owner hai
	if client != nil && client.Store != nil {
		if client.Store.ID != nil {
			candidates = append(candidates, "__BOT__"+cleanNumber(client.Store.ID.ToNonAD().User))
		}
		if !client.Store.LID.IsEmpty() {
			candidates = append(candidates, "__BOT__"+cleanNumber(client.Store.LID.ToNonAD().User))
		}
	}
	botIDs := map[string]bool{}
	plain := []string{}
	for _, c := range candidates {
		if strings.HasPrefix(c, "__BOT__") {
			botIDs[strings.TrimPrefix(c, "__BOT__")] = true
		} else {
			plain = append(plain, c)
		}
	}
	for _, id := range plain {
		if botIDs[id] {
			return true
		}
		for _, num := range ownerNumbers {
			if id == cleanNumber(num) {
				return true
			}
		}
	}
	return false
}

// ==========================================
// 👑 DYNAMIC OWNER CHECK (Calls)
// ==========================================
// کالز کے ایونٹ میں v.Info نہیں ہوتا، اس لیے اس کا فنکشن الگ سے بنانا پڑتا ہے
func isCallOwner(client *whatsmeow.Client, callerJID types.JID) bool {
	botJID := client.Store.ID.ToNonAD().User
	return callerJID.ToNonAD().User == botJID
}

// ==========================================
// ⚙️ HELPER: Toggle Settings (Dynamic ON/OFF)
// ==========================================
func handleToggleSettings(client *whatsmeow.Client, v *events.Message, columnName string, args string) {
	args = strings.ToLower(strings.TrimSpace(args))
	
	if args != "on" && args != "off" {
		replyMessage(client, v, "❌ *Usage:* `.command on` or `.command off`")
		return
	}

	state := false
	if args == "on" { state = true }

	cleanJID := client.Store.ID.ToNonAD().User

	// 🌟 DYNAMIC QUERY: یہ جس بھی کالم کا نام دو گے (anti_dm, anti_call وغیرہ)، اسے اپڈیٹ کر دے گا
	query := fmt.Sprintf("UPDATE bot_settings SET %s = ? WHERE jid = ?", columnName)
	_, err := settingsDB.Exec(query, state, cleanJID)

	if err != nil {
		react(client, v, "❌")
		replyMessage(client, v, "❌ Database error!")
		return
	}

	react(client, v, "✅")
	
	// خوبصورت ریپلائی بنانے کے لیے (مثلاً "anti_dm" کو "ANTI DM" کر دے گا)
	featureName := strings.ReplaceAll(strings.ToUpper(columnName), "_", " ")
	replyMessage(client, v, fmt.Sprintf("🛡️ *%s* is now *%s*", featureName, strings.ToUpper(args)))
}

func handleToggleSetting(client *whatsmeow.Client, v *events.Message, settingName string, dbColumn string, args string) {
	args = strings.ToLower(strings.TrimSpace(args))
	if args != "on" && args != "off" {
		replyMessage(client, v, fmt.Sprintf("❌ Invalid usage! Use: `%s on` or `%s off`", settingName, settingName))
		return
	}

	state := false
	if args == "on" { state = true }

	cleanJID := client.Store.ID.ToNonAD().User
	query := fmt.Sprintf("UPDATE bot_settings SET %s = ? WHERE jid = ?", dbColumn)
	settingsDB.Exec(query, state, cleanJID)
	
	// FIX: SendPresence اب context مانگتا ہے
	if dbColumn == "always_online" {
		if state {
			client.SendPresence(context.Background(), types.PresenceAvailable)
		} else {
			client.SendPresence(context.Background(), types.PresenceUnavailable)
		}
	}
	
	replyMessage(client, v, fmt.Sprintf("✅ *%s* has been turned *%s*", settingName, strings.ToUpper(args)))
}

func handleSetPrefix(client *whatsmeow.Client, v *events.Message, newPrefix string) {
	if newPrefix == "" {
		replyMessage(client, v, "❌ Please provide a new prefix!\nExample: `.setprefix !`")
		return
	}
	cleanJID := client.Store.ID.ToNonAD().User
	settingsDB.Exec("UPDATE bot_settings SET prefix = ? WHERE jid = ?", newPrefix, cleanJID)
	replyMessage(client, v, fmt.Sprintf("✅ Prefix successfully changed to `%s`", newPrefix))
}

func handleMode(client *whatsmeow.Client, v *events.Message, mode string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		replyMessage(client, v, "🤖 Current mode: *"+strings.ToUpper(getBotSettings(client).Mode)+"*\nUsage: `.mode public` / `.mode private` / `.mode admin`")
		return
	}
	if mode != "public" && mode != "private" && mode != "admin" {
		replyMessage(client, v, "❌ Invalid mode!\nAvailable modes: `public`, `private`, `admin`")
		return
	}
	cleanJID := client.Store.ID.ToNonAD().User
	if _, err := settingsDB.Exec("INSERT OR IGNORE INTO bot_settings (jid) VALUES (?)", cleanJID); err != nil {
		replyMessage(client, v, "❌ Database error: "+err.Error())
		return
	}
	// Mode GLOBAL hai: saare paired numbers par lagao. Pehle sirf ek
	// number ki row update hoti thi, baaki numbers public rehte thay
	// aur bot private hota hi nahi tha.
	if _, err := settingsDB.Exec("UPDATE bot_settings SET mode = ?", mode); err != nil {
		replyMessage(client, v, "❌ Database error: "+err.Error())
		return
	}
	if got := getBotSettings(client).Mode; got != mode {
		replyMessage(client, v, "❌ Mode save nahi hua (abhi: "+got+")")
		return
	}
	fmt.Printf("[MODE] mode set=%s bot=...%s\n", mode, last4(cleanJID))
	replyMessage(client, v, fmt.Sprintf("✅ Bot mode has been successfully set to *%s* (saare numbers par)", strings.ToUpper(mode)))
}

func getUptimeString(startTime int64) string {
	duration := time.Since(time.Unix(startTime, 0))
	days := int(duration.Hours() / 24)
	hours := int(duration.Hours()) % 24
	minutes := int(duration.Minutes()) % 60
	return fmt.Sprintf("%d Days, %d Hours, %d Mins", days, hours, minutes)
}


func handleStats(client *whatsmeow.Client, v *events.Message, uptimeStart int64) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	uptimeStr := getUptimeString(uptimeStart)
	ramUsage := m.Alloc / 1024 / 1024
	stats := fmt.Sprintf("📊 *SYSTEM POWER*\n\n⏱️ *Uptime:* %s\n💾 *RAM Usage:* %v MB\n⚙️ *Go Routines:* %d\n⚡ *Engine:* Llama 3 Fast", uptimeStr, ramUsage, runtime.NumGoroutine())
	replyMessage(client, v, stats)
}
