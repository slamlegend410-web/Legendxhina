package main

// Mini-bot se li gayi kaam ki commands (safe wali)
import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var warnCounts = map[string]int{}


func parseJID(s string) (types.JID, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "+", ""))
	if strings.Contains(s, "@") {
		return types.ParseJID(s)
	}
	if s == "" {
		return types.EmptyJID, fmt.Errorf("empty jid")
	}
	return types.NewJID(s, types.DefaultUserServer), nil
}

func httpGetText(u string) string {
	c := &http.Client{Timeout: 20 * time.Second}
	resp, err := c.Get(u)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return strings.TrimSpace(string(b))
}

func sendImageURL(client *whatsmeow.Client, v *events.Message, imgURL, caption string) bool {
	c := &http.Client{Timeout: 30 * time.Second}
	resp, err := c.Get(imgURL)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if len(data) == 0 {
		return false
	}
	up, err := client.Upload(context.Background(), data, whatsmeow.MediaImage)
	if err != nil {
		return false
	}
	_, err = client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
		ImageMessage: &waProto.ImageMessage{
			URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
			MediaKey: up.MediaKey, Mimetype: proto.String("image/jpeg"),
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
			FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String(caption),
		},
	})
	return err == nil
}

var duas = []string{
	"🤲 *Dua*\nAllahumma inni as'aluka 'ilman nafi'an, wa rizqan tayyiban, wa 'amalan mutaqabbalan.\n(Aye Allah, main Tujh se nafa dene wala ilm, pak rizq aur qabool amal mangta hoon)",
	"🤲 *Dua*\nRabbana atina fid-dunya hasanatan wa fil-akhirati hasanatan wa qina 'adhaban-nar.\n(Aye hamaray Rabb, hamein duniya aur aakhirat ki bhalai ata farma)",
	"🤲 *Dua*\nAllahumma a'inni 'ala dhikrika wa shukrika wa husni 'ibadatik.\n(Aye Allah, apne zikr, shukr aur behtareen ibadat par meri madad farma)",
	"🤲 *Dua*\nLa ilaha illa anta, subhanaka, inni kuntu minaz-zalimin.\n(Tere siwa koi mabood nahi, Tu pak hai, beshak main zalimon mein se tha)",
}

var azkar = []string{
	"📿 *Azkar*\nSubhanAllah wa bihamdihi — 100 martaba\n(Gunah maaf ho jate hain, samandar ki jhaag ke barabar hon tab bhi)",
	"📿 *Azkar*\nLa ilaha illallahu wahdahu la sharika lah, lahul-mulku wa lahul-hamd, wa huwa 'ala kulli shay'in qadir — 10 martaba",
	"📿 *Azkar*\nAstaghfirullah wa atubu ilayh — 100 martaba",
	"📿 *Azkar*\nAllahumma salli 'ala Muhammadin wa 'ala ali Muhammad — Durood Shareef",
}

func handleExtraCommand(client *whatsmeow.Client, v *events.Message, cmd, args string, settings BotSettings) bool {
	switch cmd {
	case "alive":
		loc, _ := time.LoadLocation("Asia/Karachi")
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		aliveCaption := fmt.Sprintf("⚡ *MA LEGEND* — is Alive!\n╭──────────────────\n│ 🤖 *Bot:* MA LEGEND\n│ 👑 *Owner:* MA LEGEND\n│ ⏱️ *Uptime:* %s\n│ 💾 *RAM:* %d MB\n│ ⚙️ *Mode:* %s\n│ 🔑 *Prefix:* %s\n│ 📅 *Date:* %s\n╰──────────────────\n❝ System online. All functions nominal. ❞",
			getUptimeString(settings.UptimeStart), mem.Alloc/1024/1024, strings.ToUpper(settings.Mode), settings.Prefix, time.Now().In(loc).Format("Mon, 02 Jan 2006, 03:04 PM"))
		if imgData, err := base64.StdEncoding.DecodeString(menuImageBase64); err == nil {
			if up, upErr := client.Upload(context.Background(), imgData, whatsmeow.MediaImage); upErr == nil {
				client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
					ImageMessage: &waProto.ImageMessage{
						URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
						MediaKey: up.MediaKey, Mimetype: proto.String("image/jpeg"),
						FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
						FileLength: proto.Uint64(uint64(len(imgData))),
						Caption:    proto.String(aliveCaption),
					},
				})
				return true
			}
		}
		replyMessage(client, v, aliveCaption)
	case "album":
		ci := getContextInfo(v)
		if ci == nil || ci.GetStanzaID() == "" || CRMDB == nil {
			replyMessage(client, v, "🖼️ *ALBUM*\nPhoto/video ko reply karke `.album` likho, bot use album style mein dobara bhej dega.")
			return true
		}
		var data []byte
		var kind string
		if err := CRMDB.QueryRow("SELECT data, media_type FROM crm_media WHERE msg_id=$1", ci.GetStanzaID()).Scan(&data, &kind); err != nil || len(data) == 0 {
			replyMessage(client, v, "❌ Ye media saved nahi hai (purani ho sakti hai). Nayi photo/video bhej kar usay reply karke `.album` likho.")
			return true
		}
		if kind == "video" {
			up, err := client.Upload(context.Background(), data, whatsmeow.MediaVideo)
			if err != nil { replyMessage(client, v, "❌ Album bhejna fail ho gaya."); return true }
			client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{VideoMessage: &waProto.VideoMessage{
				URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
				Mimetype: proto.String("video/mp4"), FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
				FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String("🖼️ *MA LEGEND Album*"),
			}})
		} else {
			up, err := client.Upload(context.Background(), data, whatsmeow.MediaImage)
			if err != nil { replyMessage(client, v, "❌ Album bhejna fail ho gaya."); return true }
			client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{ImageMessage: &waProto.ImageMessage{
				URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath), MediaKey: up.MediaKey,
				Mimetype: proto.String("image/jpeg"), FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
				FileLength: proto.Uint64(uint64(len(data))), Caption: proto.String("🖼️ *MA LEGEND Album*"),
			}})
		}
	case "ping":
		start := time.Now()
		replyMessage(client, v, "🏓 Pong!")
		replyMessage(client, v, fmt.Sprintf("⚡ Speed: %dms", time.Since(start).Milliseconds()))
	case "uptime":
		replyMessage(client, v, "⏱️ *Uptime:* "+getUptimeString(settings.UptimeStart))
	case "botinfo", "info":
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		replyMessage(client, v, fmt.Sprintf("👑 *MA LEGEND — Bot Info*\n👤 Owner: MA LEGEND\n⚙️ Mode: %s\n⏱️ Uptime: %s\n💾 RAM: %d MB\n🐹 Go: %s", strings.ToUpper(settings.Mode), getUptimeString(settings.UptimeStart), m.Alloc/1024/1024, runtime.Version()))
	case "ram":
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		replyMessage(client, v, fmt.Sprintf("💾 *RAM Usage:* %d MB / %d MB", m.Alloc/1024/1024, m.Sys/1024/1024))
	case "owner":
		replyMessage(client, v, "👑 *Owner:* MA LEGEND (LEGEND MOD)\n🤖 Bot: MA LEGEND Official\n✨ Apps • Websites • Games • Editing • Design")
	case "joke":
		txt := httpGetText("https://official-joke-api.appspot.com/random_joke")
		var j struct{ Setup, Punchline string }
		if json.Unmarshal([]byte(txt), &j) == nil && j.Setup != "" {
			replyMessage(client, v, "😂 "+j.Setup+"\n\n"+j.Punchline)
		} else {
			replyMessage(client, v, "😂 Teacher: Tum late kyun hue?\nStudent: Sir, raste mein board tha 'Aage school hai, ahista chalo'!")
		}
	case "quote":
		txt := httpGetText("https://zenquotes.io/api/random")
		var q []struct{ Q, A string }
		if json.Unmarshal([]byte(txt), &q) == nil && len(q) > 0 {
			replyMessage(client, v, "💬 \""+q[0].Q+"\"\n— "+q[0].A)
		} else {
			replyMessage(client, v, "💬 \"Mehnat itni khamoshi se karo ke kamyabi shor macha de.\"")
		}
	case "fact":
		txt := httpGetText("https://uselessfacts.jsph.pl/api/v2/facts/random?language=en")
		var f struct{ Text string }
		if json.Unmarshal([]byte(txt), &f) == nil && f.Text != "" {
			replyMessage(client, v, "🧠 *Fact:* "+f.Text)
		} else {
			replyMessage(client, v, "🧠 *Fact:* Shehad kabhi kharab nahi hota.")
		}
	case "dua":
		replyMessage(client, v, duas[time.Now().Unix()%int64(len(duas))])
	case "azkar", "zikr":
		replyMessage(client, v, azkar[time.Now().Unix()%int64(len(azkar))])
	case "tasbeeh":
		replyMessage(client, v, "📿 *Tasbeeh*\nSubhanAllah ×33\nAlhamdulillah ×33\nAllahu Akbar ×34\n\nHar namaz ke baad parhna sunnat hai ✨")
	case "time":
		replyMessage(client, v, "🕐 *Time:* "+time.Now().Format("03:04:05 PM")+"\n📅 *Date:* "+time.Now().Format("02 Jan 2006, Monday"))
	case "calc":
		if args == "" {
			replyMessage(client, v, "🧮 Example: `.calc 25*4+10`")
			return true
		}
		txt := httpGetText("https://api.mathjs.org/v4/?expr=" + url.QueryEscape(args))
		if txt != "" && !strings.Contains(txt, "error") {
			replyMessage(client, v, "🧮 "+args+" = *"+txt+"*")
		} else {
			replyMessage(client, v, "❌ Ghalat expression hai.")
		}
	case "currency":
		parts := strings.Fields(strings.ToUpper(args))
		if len(parts) < 3 {
			replyMessage(client, v, "💱 Example: `.currency 100 USD PKR`")
			return true
		}
		amt, _ := strconv.ParseFloat(parts[0], 64)
		txt := httpGetText(fmt.Sprintf("https://api.frankfurter.app/latest?amount=%f&from=%s&to=%s", amt, parts[1], parts[2]))
		var r struct {
			Rates map[string]float64
		}
		if json.Unmarshal([]byte(txt), &r) == nil && r.Rates[parts[2]] > 0 {
			replyMessage(client, v, fmt.Sprintf("💱 %s %s = *%.2f %s*", parts[0], parts[1], r.Rates[parts[2]], parts[2]))
		} else {
			replyMessage(client, v, "❌ Currency code check karo (USD, PKR, EUR...)")
		}
	case "define":
		if args == "" {
			replyMessage(client, v, "📖 Example: `.define legend`")
			return true
		}
		txt := httpGetText("https://api.dictionaryapi.dev/api/v2/entries/en/" + url.PathEscape(args))
		var d []struct {
			Meanings []struct {
				PartOfSpeech string
				Definitions  []struct{ Definition string }
			}
		}
		if json.Unmarshal([]byte(txt), &d) == nil && len(d) > 0 && len(d[0].Meanings) > 0 && len(d[0].Meanings[0].Definitions) > 0 {
			replyMessage(client, v, "📖 *"+args+"* ("+d[0].Meanings[0].PartOfSpeech+")\n"+d[0].Meanings[0].Definitions[0].Definition)
		} else {
			replyMessage(client, v, "❌ Ye lafz dictionary mein nahi mila.")
		}
	case "wiki":
		if args == "" {
			replyMessage(client, v, "🌐 Example: `.wiki Pakistan`")
			return true
		}
		txt := httpGetText("https://en.wikipedia.org/api/rest_v1/page/summary/" + url.PathEscape(strings.ReplaceAll(args, " ", "_")))
		var w struct{ Title, Extract string }
		if json.Unmarshal([]byte(txt), &w) == nil && w.Extract != "" {
			ext := w.Extract
			if len(ext) > 900 {
				ext = ext[:900] + "..."
			}
			replyMessage(client, v, "🌐 *"+w.Title+"*\n"+ext)
		} else {
			replyMessage(client, v, "❌ Wikipedia par nahi mila.")
		}
	case "wallpaper":
		if !sendImageURL(client, v, "https://picsum.photos/1080/1920", "🖼️ *LEGEND Wallpaper*") {
			replyMessage(client, v, "❌ Wallpaper nahi mila, dobara try karo.")
		}
	case "meme":
		txt := httpGetText("https://meme-api.com/gimme")
		var mm struct{ Title, URL string }
		if json.Unmarshal([]byte(txt), &mm) == nil && mm.URL != "" {
			if !sendImageURL(client, v, mm.URL, "😂 "+mm.Title) {
				replyMessage(client, v, "😂 "+mm.Title+"\n"+mm.URL)
			}
		} else {
			replyMessage(client, v, "❌ Meme nahi mila.")
		}
	case "passgen":
		const chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789@#$%"
		pass := make([]byte, 16)
		for i := range pass {
			n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
			pass[i] = chars[n.Int64()]
		}
		replyMessage(client, v, "🔐 *Strong Password:*\n`"+string(pass)+"`")
	case "qr":
		if args == "" {
			replyMessage(client, v, "🔳 Example: `.qr https://example.com`")
			return true
		}
		if !sendImageURL(client, v, "https://api.qrserver.com/v1/create-qr-code/?size=600x600&data="+url.QueryEscape(args), "🔳 QR Code") {
			replyMessage(client, v, "❌ QR nahi bana.")
		}
	case "shorturl":
		if args == "" {
			replyMessage(client, v, "🔗 Example: `.shorturl https://example.com`")
			return true
		}
		txt := httpGetText("https://is.gd/create.php?format=simple&url=" + url.QueryEscape(args))
		if strings.HasPrefix(txt, "http") {
			replyMessage(client, v, "🔗 *Short Link:* "+txt)
		} else {
			replyMessage(client, v, "❌ Link short nahi hua.")
		}
	case "base64":
		if args == "" {
			replyMessage(client, v, "🔤 Example: `.base64 hello`")
			return true
		}
		replyMessage(client, v, "🔤 *Base64:*\n`"+base64.StdEncoding.EncodeToString([]byte(args))+"`")
	case "hash":
		if args == "" {
			replyMessage(client, v, "🔒 Example: `.hash hello`")
			return true
		}
		h := sha256.Sum256([]byte(args))
		replyMessage(client, v, "🔒 *SHA256:*\n`"+hex.EncodeToString(h[:])+"`")
	case "echo":
		if args != "" {
			replyMessage(client, v, args)
		}
	case "readmore":
		replyMessage(client, v, args+"\n"+strings.Repeat("\u200e", 4000)+"\n👑 MA LEGEND")
	case "warn":
		if !v.Info.IsGroup {
			replyMessage(client, v, "❌ Ye command sirf group mein hai.")
			return true
		}
		target := strings.TrimSpace(strings.ReplaceAll(args, "@", ""))
		if ext := v.Message.GetExtendedTextMessage(); ext != nil && ext.ContextInfo != nil && len(ext.ContextInfo.MentionedJID) > 0 {
			target = strings.Split(ext.ContextInfo.MentionedJID[0], "@")[0]
		}
		if target == "" {
			replyMessage(client, v, "⚠️ Example: `.warn @user` ya `.warn 923001234567`")
			return true
		}
		key := v.Info.Chat.String() + ":" + target
		warnCounts[key]++
		replyMessage(client, v, fmt.Sprintf("⚠️ *Warning %d/3* — +%s\n3 warnings par kick ho jayega!", warnCounts[key], target))
	case "resetwarn":
		target := strings.TrimSpace(strings.ReplaceAll(args, "@", ""))
		delete(warnCounts, v.Info.Chat.String()+":"+target)
		replyMessage(client, v, "✅ Warnings reset ho gayi: +"+target)
	case "groupinfo", "membercount", "listadmins", "randommember":
		if !v.Info.IsGroup {
			replyMessage(client, v, "❌ Ye command sirf group mein hai.")
			return true
		}
		info, err := client.GetGroupInfo(context.Background(), v.Info.Chat)
		if err != nil {
			replyMessage(client, v, "❌ Group info nahi mili.")
			return true
		}
		admins := []string{}
		for _, p := range info.Participants {
			if p.IsAdmin || p.IsSuperAdmin {
				admins = append(admins, "+"+p.JID.User)
			}
		}
		switch cmd {
		case "membercount":
			replyMessage(client, v, fmt.Sprintf("👥 *Members:* %d", len(info.Participants)))
		case "listadmins":
			replyMessage(client, v, "🛡️ *Group Admins:*\n"+strings.Join(admins, "\n"))
		case "randommember":
			if len(info.Participants) > 0 {
				n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(info.Participants))))
				replyMessage(client, v, "🎲 *Random Member:* +"+info.Participants[n.Int64()].JID.User)
			}
		default:
			replyMessage(client, v, fmt.Sprintf("👥 *%s*\n👤 Members: %d\n🛡️ Admins: %d\n📝 %s", info.Name, len(info.Participants), len(admins), info.Topic))
		}
	case "grouplink":
		if !v.Info.IsGroup {
			replyMessage(client, v, "❌ Ye command sirf group mein hai.")
			return true
		}
		link, err := client.GetGroupInviteLink(context.Background(), v.Info.Chat, false)
		if err == nil {
			replyMessage(client, v, "🔗 *Group Link:*\n"+link)
		} else {
			replyMessage(client, v, "❌ Link nahi mila, bot ko admin banao.")
		}

	case "lyrics":
		if args == "" {
			replyMessage(client, v, "🎵 Example: `.lyrics song name`")
			return true
		}
		txt := httpGetText("https://lrclib.net/api/search?q=" + url.QueryEscape(args))
		var lr []struct {
			PlainLyrics string `json:"plainLyrics"`
			TrackName   string `json:"trackName"`
			ArtistName  string `json:"artistName"`
		}
		lyricsText := ""
		if json.Unmarshal([]byte(txt), &lr) == nil {
			for _, r := range lr {
				if r.PlainLyrics != "" {
					lyricsText = r.PlainLyrics
					break
				}
			}
		}
		if lyricsText != "" {
			lyr := lyricsText
			if len(lyr) > 3000 {
				lyr = lyr[:3000] + "..."
			}
			replyMessage(client, v, "🎵 *Lyrics: "+args+"*\n\n"+lyr)
		} else {
			replyMessage(client, v, "❌ Lyrics nahi mile. Song ka naam sahi likho, maslan `.lyrics Yellow Coldplay`")
		}
	case "prayertime", "namaz":
		city := args
		if city == "" {
			city = "Lahore"
		}
		txt := httpGetText("https://api.aladhan.com/v1/timingsByCity?city=" + url.QueryEscape(city) + "&country=PK&method=1")
		var pr struct {
			Data struct {
				Timings map[string]string
			}
		}
		if json.Unmarshal([]byte(txt), &pr) == nil && len(pr.Data.Timings) > 0 {
			t := pr.Data.Timings
			replyMessage(client, v, fmt.Sprintf("🕌 *Namaz Timings — %s*\n🌅 Fajr: %s\n☀️ Dhuhr: %s\n🌤️ Asr: %s\n🌇 Maghrib: %s\n🌙 Isha: %s", city, t["Fajr"], t["Dhuhr"], t["Asr"], t["Maghrib"], t["Isha"]))
		} else {
			replyMessage(client, v, "❌ Sheher ka naam check karo.")
		}
	case "quran":
		txt := httpGetText("https://api.alquran.cloud/v1/ayah/random/editions/quran-uthmani,en.asad")
		var q struct {
			Data []struct {
				Text   string
				Number int
				Surah  struct {
					EnglishName string
					Number      int
				}
			}
		}
		if json.Unmarshal([]byte(txt), &q) == nil && len(q.Data) >= 2 {
			replyMessage(client, v, fmt.Sprintf("📖 *Quran — %s (%d)*\n\n%s\n\n%s", q.Data[0].Surah.EnglishName, q.Data[0].Surah.Number, q.Data[0].Text, q.Data[1].Text))
		} else {
			replyMessage(client, v, "📖 *Quran*\n\"Beshak Allah sabr karne walon ke sath hai.\" (Al-Baqarah 2:153)")
		}
	case "hadith":
		hadiths := []string{
			"📜 *Hadith*\n\"Tum mein se behtareen wo hai jo Quran seekhe aur sikhaye.\" (Bukhari)",
			"📜 *Hadith*\n\"Safai iman ka hissa hai.\" (Muslim)",
			"📜 *Hadith*\n\"Jo Allah aur aakhirat ke din par iman rakhta hai, wo achi baat kahe ya khamosh rahe.\" (Bukhari)",
			"📜 *Hadith*\n\"Aasaniyan paida karo, mushkilaat na banao.\" (Bukhari)",
		}
		replyMessage(client, v, hadiths[time.Now().Unix()%int64(len(hadiths))])
	case "github":
		if args == "" {
			replyMessage(client, v, "🐙 Example: `.github slamlegend410-web`")
			return true
		}
		txt := httpGetText("https://api.github.com/users/" + url.PathEscape(args))
		var g struct {
			Login, Name, Bio string
			PublicRepos      int `json:"public_repos"`
			Followers        int
			Following        int
		}
		if json.Unmarshal([]byte(txt), &g) == nil && g.Login != "" {
			replyMessage(client, v, fmt.Sprintf("🐙 *GitHub: %s*\n👤 %s\n📝 %s\n📦 Repos: %d\n👥 Followers: %d | Following: %d", g.Login, g.Name, g.Bio, g.PublicRepos, g.Followers, g.Following))
		} else {
			replyMessage(client, v, "❌ GitHub user nahi mila.")
		}
	case "ip":
		if args == "" {
			replyMessage(client, v, "🌍 Example: `.ip 8.8.8.8`")
			return true
		}
		txt := httpGetText("http://ip-api.com/json/" + url.PathEscape(args))
		var ip struct {
			Country, RegionName, City, ISP, Query string
		}
		if json.Unmarshal([]byte(txt), &ip) == nil && ip.Country != "" {
			replyMessage(client, v, fmt.Sprintf("🌍 *IP Info: %s*\n🏳️ Country: %s\n🏙️ City: %s, %s\n📡 ISP: %s", ip.Query, ip.Country, ip.City, ip.RegionName, ip.ISP))
		} else {
			replyMessage(client, v, "❌ IP info nahi mili.")
		}
	case "getpp", "profile":
		target := strings.TrimSpace(strings.ReplaceAll(args, "@", ""))
		if target == "" {
			target = v.Info.Sender.User
		}
		jid, err := parseJID(target)
		if err != nil {
			replyMessage(client, v, "❌ Number ghalat hai.")
			return true
		}
		pic, err := client.GetProfilePictureInfo(context.Background(), jid, nil)
		if err == nil && pic != nil && pic.URL != "" {
			if !sendImageURL(client, v, pic.URL, "🖼️ Profile Picture: +"+target) {
				replyMessage(client, v, "🖼️ "+pic.URL)
			}
		} else {
			replyMessage(client, v, "❌ Profile pic nahi mili (private ho sakti hai).")
		}
	case "poll":
		parts := strings.Split(args, "|")
		if len(parts) < 3 {
			replyMessage(client, v, "📊 Example: `.poll Best bot? | LEGEND | Dusra`")
			return true
		}
		options := []string{}
		for _, o := range parts[1:] {
			options = append(options, strings.TrimSpace(o))
		}
		pollMsg := client.BuildPollCreation(strings.TrimSpace(parts[0]), options, 1)
		client.SendMessage(context.Background(), v.Info.Chat, pollMsg)
	case "broadcast":
		if !v.Info.IsFromMe {
			replyMessage(client, v, "❌ Ye sirf owner ke liye hai.")
			return true
		}
		if args == "" {
			replyMessage(client, v, "📢 Example: `.broadcast Assalam o Alaikum sab ko!`")
			return true
		}
		if CRMDB == nil {
			replyMessage(client, v, "❌ Database connected nahi.")
			return true
		}
		rows, err := CRMDB.Query("SELECT DISTINCT chat_jid FROM crm_chats LIMIT 100")
		if err != nil {
			replyMessage(client, v, "❌ Chats nahi mile.")
			return true
		}
		defer rows.Close()
		sent := 0
		for rows.Next() {
			var chatJID string
			if rows.Scan(&chatJID) != nil || chatJID == "" {
				continue
			}
			jid, jerr := parseJID(chatJID)
			if jerr != nil {
				continue
			}
			if _, serr := client.SendMessage(context.Background(), jid, &waProto.Message{Conversation: proto.String("📢 *MA LEGEND Broadcast*\n\n" + args)}); serr == nil {
				sent++
			}
			time.Sleep(2 * time.Second)
		}
		replyMessage(client, v, fmt.Sprintf("✅ Broadcast %d chats ko bhej diya.", sent))
	case "setbio":
		if !v.Info.IsFromMe {
			replyMessage(client, v, "❌ Ye sirf owner ke liye hai.")
			return true
		}
		if err := client.SetStatusMessage(context.Background(), types.SetStatusInput{Text: &args}); err == nil {
			replyMessage(client, v, "✅ Bio update ho gaya: "+args)
		} else {
			replyMessage(client, v, "❌ Bio update nahi hua.")
		}

	case "follow", "channel", "joinchannel":
		replyMessage(client, v, "👑 *MA LEGEND — Official Channel*\n\n📢 Hamaray WhatsApp channel ko join karo, roz nayi updates aur bot features sab se pehle yahan milenge!\n\n🔗 https://whatsapp.com/channel/0029VarS46O3QxRtTZO0z60x\n\n👆 Link par tap karke *Follow* dabao ✨")
	default:
		return false
	}
	return true
}
