package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"strings"
	"time"
	"google.golang.org/protobuf/proto"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"github.com/gorilla/websocket"
	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
)


// ==========================================
// 🌐 GLOBAL VARIABLES
// ==========================================
var activeClients = make(map[string]*whatsmeow.Client)
var clientsMutex sync.RWMutex
var dbContainer *sqlstore.Container

// ==========================================
// 🔌 WEBSOCKET VARIABLES
// ==========================================
var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true // یہ Flutter ایپ کو کنیکٹ ہونے کی اجازت دے گا
	},
}
var wsClients = make(map[*websocket.Conn]bool)
var wsMutex sync.Mutex


// Mini-bot wala Android login identity: WhatsApp view-once sirf mobile
// device ko bhejta hai, web device ko khali envelope milta hai.
func setupAndroidIdentity() {
	store.DeviceProps.Os = proto.String("Chrome")
	platformAndroid := waCompanionReg.DeviceProps_ANDROID_PHONE
	store.DeviceProps.PlatformType = &platformAndroid
	ua := store.BaseClientPayload.UserAgent
	platform := waWa6.ClientPayload_UserAgent_ANDROID
	ua.Platform = &platform
	ua.Device = proto.String("Android")
	ua.OsVersion = proto.String("0.1")
	ua.OsBuildNumber = proto.String("0.1")
	store.BaseClientPayload.WebInfo = nil
	fmt.Println("📱 Android companion identity set (view-once ke liye)")
}

// Pairing Chrome identity se karo (Google Chrome Ubuntu dikhega,
// WhatsApp Business bhi accept karega). Pair hone ke baad login
// Android identity par wapas chala jata hai (.vv ke liye).
func setupChromeIdentity() {
	store.DeviceProps.Os = proto.String("Ubuntu")
	platformChrome := waCompanionReg.DeviceProps_CHROME
	store.DeviceProps.PlatformType = &platformChrome
	ua := store.BaseClientPayload.UserAgent
	platform := waWa6.ClientPayload_UserAgent_WEB
	ua.Platform = &platform
	ua.Device = proto.String("Desktop")
	store.BaseClientPayload.WebInfo = &waWa6.ClientPayload_WebInfo{
		WebSubPlatform: waWa6.ClientPayload_WebInfo_WEB_BROWSER.Enum(),
	}
	fmt.Println("🌐 Chrome pairing identity set")
}

// ==========================================
// 📂 1. DATABASE INITIALIZATION
// ==========================================
func initDB() {
	setupAndroidIdentity()
	dbLog := waLog.Noop

	err := os.MkdirAll("./data", 0755)
	if err != nil {
		log.Fatal("❌ Data directory create error:", err)
	}

	if dbURL := normalizeDBURL(os.Getenv("DATABASE_URL")); dbURL != "" {
		// Postgres mein session save karo taake redeploy/restart par pairing khatam na ho
		dbContainer, err = sqlstore.New(context.Background(), "postgres", dbURL, dbLog)
		if err != nil {
			log.Println("⚠️ Postgres session store error, SQLite use kar raha hoon:", err)
			dbContainer, err = sqlstore.New(context.Background(), "sqlite3", "file:./data/sessions.db?_foreign_keys=on", dbLog)
		} else {
			log.Println("✅ WhatsApp sessions Postgres mein save hongi (permanent)")
		}
	} else {
		dbContainer, err = sqlstore.New(context.Background(), "sqlite3", "file:./data/sessions.db?_foreign_keys=on", dbLog)
	}
	if err != nil {
		log.Fatal("❌ Database connection error:", err)
	}
	
	log.Println("✅ SQLite Database Initialized Successfully!")
}

// ==========================================
// 🔄 2. AUTO-CONNECT ALL SESSIONS
// ==========================================
func RunAllSessions() {
	devices, err := dbContainer.GetAllDevices(context.Background())
	if err != nil {
		log.Println("❌ Error fetching devices:", err)
		return
	}

	for _, device := range devices {
		clientLog := waLog.Stdout("Client", "ERROR", true)
		client := whatsmeow.NewClient(device, clientLog)

		client.AddEventHandler(func(evt interface{}) {
			EventHandler(client, evt)
		})

		err := client.Connect()
		if err != nil {
			log.Printf("❌ Failed to auto-connect session %s: %v", device.ID.User, err)
			continue
		}

		clientsMutex.Lock()
		activeClients[device.ID.User] = client
		clientsMutex.Unlock()

		log.Printf("🟢 Session %s successfully auto-connected!", device.ID.User)
	}
}

// ==========================================
// 📱 3. PAIRING NEW SESSION
// ==========================================
func ConnectNewSession(w http.ResponseWriter, r *http.Request) {
	phone := r.URL.Query().Get("phone")
	if phone == "" {
		http.Error(w, "Phone number required", http.StatusBadRequest)
		return
	}

	phone = strings.ReplaceAll(phone, "+", "")
	phone = strings.ReplaceAll(phone, " ", "")
	phone = strings.ReplaceAll(phone, "-", "")

	// 1. نیا ڈیوائس اسٹور تیار کریں
	deviceStore := dbContainer.NewDevice()
	
	// واٹس میو کی آفیشل اور 100% کمپائل ہونے والی ڈیفالٹ سیٹنگز
	setupChromeIdentity()

	clientLog := waLog.Noop
	client := whatsmeow.NewClient(deviceStore, clientLog)

	client.AddEventHandler(func(evt interface{}) {
		EventHandler(client, evt)
	})

	// 2. واٹس ایپ سرور سے کنکشن قائم کریں
	err := client.Connect()
	if err != nil {
		http.Error(w, "Failed to connect to WhatsApp servers", http.StatusInternalServerError)
		return
	}

	// یہاں بھی آفیشل اور گارنٹیڈ 'PairClientChrome' استعمال کیا گیا ہے
	code, err := client.PairPhone(context.Background(), phone, true, whatsmeow.PairClientChrome, "Chrome (Ubuntu)")
	if err != nil {
		http.Error(w, "Failed to get pairing code", http.StatusInternalServerError)
		client.Disconnect()
		return
	}

	formattedCode := code
	if len(code) == 8 {
		formattedCode = code[:4] + "-" + code[4:]
	}

	w.WriteHeader(http.StatusOK)
	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprintf(w, "%s", formattedCode)

	log.Printf("🔗 Pairing code [%s] generated via Web for: %s", formattedCode, phone)

	// Pairing complete hote hi bot ko active list mein add karo (admin panel ke liye)
	go func() {
		for i := 0; i < 200; i++ {
			if client.Store != nil && client.Store.ID != nil {
				botID := strings.Split(strings.Split(client.Store.ID.User, "@")[0], ":")[0]
				clientsMutex.Lock()
				activeClients[botID] = client
				clientsMutex.Unlock()
				log.Printf("🟢 [ONLINE] Naya bot %s active list mein add ho gaya", botID)
				return
			}
			time.Sleep(3 * time.Second)
		}
	}()
}




// ==========================================
// ⚡ 4. WEBSOCKET HANDLERS
// ==========================================
func HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("⚠️ WebSocket Upgrade Error: %v", err)
		return
	}
	defer ws.Close()

	wsMutex.Lock()
	wsClients[ws] = true
	wsMutex.Unlock()
	
	log.Println("🟢 Flutter App Connected to WebSocket!")

	for {
		_, _, err := ws.ReadMessage()
		if err != nil {
			log.Println("🔴 Flutter App Disconnected!")
			wsMutex.Lock()
			delete(wsClients, ws)
			wsMutex.Unlock()
			break
		}
	}
}

func BroadcastToWebsocket(payload map[string]interface{}) {
	wsMutex.Lock()
	defer wsMutex.Unlock()

	for client := range wsClients {
		err := client.WriteJSON(payload)
		if err != nil {
			log.Printf("⚠️ WebSocket Send Error: %v", err)
			client.Close()
			delete(wsClients, client)
		}
	}
}

// ==========================================
// 🚀 5. MAIN ENGINE START
// ==========================================
func main() {
	log.Println("🚀 Starting Silent Nexus Engine...")

	// 1. پرانی SQLite ڈیٹا بیس
	initDB()
    initSettingsDB()
	initGroupDB()
	// 2. 💾 ہماری نئی CRM (PostgreSQL) ڈیٹا بیس (save.go میں موجود ہے)
	InitCRMDB()
	go func() {
		for {
			time.Sleep(60 * time.Second)
			if CRMDB == nil {
				InitCRMDB()
				go RunAllSessions()
			}
		}
	}()

	// 3. سیشنز چلائیں
	go RunAllSessions()

	// 🌐 CORS Middleware: یہ براؤزر کو ریکویسٹ الاؤ کرے گا
	corsHandler := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*") // سب کو اجازت دیں
			w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS, PUT, DELETE")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, X-Admin-Key")

			// اگر براؤزر صرف کنکشن چیک کر رہا ہے (Preflight request)
			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusOK)
				return
			}

			next.ServeHTTP(w, r)
		})
	}

	// ⚡ اب اپنے تمام روٹس کو اس Middleware کے اندر لپیٹ دیں
	mux := http.NewServeMux()

	// 4. ویب سرور کی سیٹنگز (یہاں http کی جگہ mux کر دیا گیا ہے)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, "index.html")
	})
	// 👑 Admin Panel page: browser mein /admin kholo
	adminPage := func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "admin.html")
	}
	mux.HandleFunc("/admin", adminPage)
	mux.HandleFunc("/admin.html", adminPage)
	mux.HandleFunc("/training", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "training.html") })
	mux.HandleFunc("/pair", ConnectNewSession)
	mux.HandleFunc("/ws", HandleWebSocket)

	// ⚡ باقی تمام API روٹس
	mux.HandleFunc("/api/chats", requireAdmin(GetChatsAPI))
	mux.HandleFunc("/api/groups_channels", requireAdmin(GetGroupsChannelsAPI))
	mux.HandleFunc("/api/follow_channel", requireAdmin(FollowChannelAPI))
	mux.HandleFunc("/api/rename_channel", requireAdmin(RenameChannelAPI))
	mux.HandleFunc("/api/media", requireAdmin(MediaAPI))
	mux.HandleFunc("/api/bot_settings", requireAdmin(BotSettingsAPI))
	mux.HandleFunc("/api/panel_stats", requireAdmin(PanelStatsAPI))
	mux.HandleFunc("/api/group_members", requireAdmin(GroupMembersAPI))
	mux.HandleFunc("/api/group_member_action", requireAdmin(GroupMemberActionAPI))
	mux.HandleFunc("/api/messages", requireAdmin(GetMessagesAPI))
	mux.HandleFunc("/api/send", requireAdmin(SendMessageAPI))
	mux.HandleFunc("/api/clear_history", requireAdmin(ClearBotHistoryAPI))
	
	// ⚡ VIP Admin / Full WhatsApp API Features
	mux.HandleFunc("/api/delete_message", requireAdmin(DeleteMessageAPI)) // Revoke / Delete For Everyone
	mux.HandleFunc("/api/delete_chat", requireAdmin(DeleteChatAPI)) // Delete chat / clear messages
	mux.HandleFunc("/api/send_reaction", requireAdmin(SendReactionAPI)) // React to message
	mux.HandleFunc("/api/block_user", requireAdmin(BlockUserAPI)) // Block/Unblock
	mux.HandleFunc("/api/send_media", requireAdmin(SendMediaAPI)) // Send images/video/audio (multipart)
	
	// ⚡ Admin & Auth APIs (VIP Version)
	mux.HandleFunc("/api/auth/login", LoginAPI)
	mux.HandleFunc("/api/admin/keys/create", requireAdmin(CreateKeyAPI))
	mux.HandleFunc("/api/admin/keys", requireAdmin(GetKeysAPI))
	mux.HandleFunc("/api/admin/keys/delete", requireAdmin(DeleteKeyAPI))
	mux.HandleFunc("/api/admin/keys/edit", requireAdmin(EditKeyAPI))   // 👈 نیا ایڈٹ روٹ
	mux.HandleFunc("/api/admin/active_bots", requireAdmin(GetActiveBotsAPI)) // 👈 ایکٹو بوٹس کی لسٹ لانے کا روٹ

	port := os.Getenv("PORT")
	if port == "" { port = "8080" }

	fmt.Printf("🚀 VIP Server running on port %s\n", port)
	
	// 👈 اب http.ListenAndServe میں mux کو corsHandler کے ساتھ چلائیں
	http.ListenAndServe(":"+port, corsHandler(mux))
}
