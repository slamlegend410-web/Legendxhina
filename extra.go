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
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var warnCounts = map[string]int{}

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
		if imgData, err := base64.StdEncoding.DecodeString(menuImageBase64); err == nil {
			if up, upErr := client.Upload(context.Background(), imgData, whatsmeow.MediaImage); upErr == nil {
				client.SendMessage(context.Background(), v.Info.Chat, &waProto.Message{
					ImageMessage: &waProto.ImageMessage{
						URL: proto.String(up.URL), DirectPath: proto.String(up.DirectPath),
						MediaKey: up.MediaKey, Mimetype: proto.String("image/jpeg"),
						FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256,
						FileLength: proto.Uint64(uint64(len(imgData))),
						Caption:    proto.String("👑 *LEGEND x HINA* is ALIVE 🟢\n⏱️ Uptime: " + getUptimeString(settings.UptimeStart) + "\n⚙️ Mode: " + strings.ToUpper(settings.Mode) + "\n✨ Powered by MA LEGEND"),
					},
				})
				return true
			}
		}
		replyMessage(client, v, "👑 *LEGEND x HINA* is ALIVE 🟢\n⏱️ Uptime: "+getUptimeString(settings.UptimeStart))
	case "ping":
		start := time.Now()
		replyMessage(client, v, "🏓 Pong!")
		replyMessage(client, v, fmt.Sprintf("⚡ Speed: %dms", time.Since(start).Milliseconds()))
	case "uptime":
		replyMessage(client, v, "⏱️ *Uptime:* "+getUptimeString(settings.UptimeStart))
	case "botinfo", "info":
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		replyMessage(client, v, fmt.Sprintf("👑 *LEGEND x HINA — Bot Info*\n👤 Owner: MA LEGEND\n⚙️ Mode: %s\n⏱️ Uptime: %s\n💾 RAM: %d MB\n🐹 Go: %s", strings.ToUpper(settings.Mode), getUptimeString(settings.UptimeStart), m.Alloc/1024/1024, runtime.Version()))
	case "ram":
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		replyMessage(client, v, fmt.Sprintf("💾 *RAM Usage:* %d MB / %d MB", m.Alloc/1024/1024, m.Sys/1024/1024))
	case "owner":
		replyMessage(client, v, "👑 *Owner:* MA LEGEND (LEGEND MOD)\n🤖 Bot: LEGEND x HINA Official\n✨ Apps • Websites • Games • Editing • Design")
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
		replyMessage(client, v, args+"\n"+strings.Repeat("\u200e", 4000)+"\n👑 LEGEND x HINA")
	case "warn":
		if !v.Info.IsGroup {
			replyMessage(client, v, "❌ Ye command sirf group mein hai.")
			return true
		}
		target := strings.TrimSpace(strings.ReplaceAll(args, "@", ""))
		if target == "" {
			replyMessage(client, v, "⚠️ Example: `.warn 923001234567`")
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
	default:
		return false
	}
	return true
}
