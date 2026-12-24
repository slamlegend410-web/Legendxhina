package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"bufio"
	"net/url"
	"bytes"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// ==========================================
// 🛡️ STATE CACHES
// ==========================================
type MediaSession struct {
	Results  []SearchResult
	SenderID string
}

type SearchResult struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}


type YTDownloadState struct {
	Url      string
	SenderID string
}

var ytSearchCache = make(map[string]MediaSession)
var ttSearchCache = make(map[string]MediaSession)
var ytQualityCache = make(map[string]YTDownloadState)

// ==========================================
// 🌐 CONSTANTS & API STRUCTS
// ==========================================
type APIResponse struct {
	Success     bool   `json:"success"`
	Title       string `json:"title"`
	Resolution  string `json:"resolution"`
	DownloadURL string `json:"download_url"`
}

// واٹس ایپ کی سیف لمٹ: 1.8 GB (بائٹس میں)
const MaxWhatsAppSize int64 = 1932735283 // 1.8 GB in bytes
const SafeMarginMB = 1800.0

// ==========================================
// 🚀 1. API DOWNLOADER (For YT & TikTok)
// ===================/=======================
// 1️⃣ TIER 1: API DOWNLOAD FUNCTION
// 1️⃣ TIER 1: API DOWNLOAD FUNCTION
func downloadViaAPI(client *whatsmeow.Client, v *events.Message, targetUrl, resolution string, isAudio bool) {
	// ==========================================
	// 🛑 URL VALIDATION & CONVERSION
	// ==========================================
	if !strings.Contains(targetUrl, "http") {
		replyMessage(client, v, "⚠️ Please provide a valid link.")
		return
	}

	// 🔧 یوٹیوب لنک کنورٹر (youtube.com/watch -> youtu.be)
	if strings.Contains(targetUrl, "youtube.com/watch") {
		parsedUrl, err := url.Parse(targetUrl)
		if err == nil {
			videoID := parsedUrl.Query().Get("v")
			if videoID != "" {
				// لنک کو شارٹ فارمیٹ میں بدل دیا
				targetUrl = fmt.Sprintf("https://youtu.be/%s", videoID)
				fmt.Printf("🔧 https://www.collinsdictionary.com/us/dictionary/english/convert: %s\n", targetUrl)
			}
		}
	}

	// ==========================================
	// 🌀 DYNAMIC REACTION ANIMATION (Loading State)
	// ==========================================
	doneAnim := make(chan bool)
	animating := true

	stopAnim := func() {
		if animating {
			close(doneAnim)
			animating = false
		}
	}
	defer stopAnim() 

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		emojis := []string{"⏳", "⏬", "📥", "🔄", "⬇️"}
		i := 0
		for {
			select {
			case <-doneAnim:
				return
			case <-ticker.C:
				react(client, v, emojis[i%len(emojis)])
				i++
			}
		}
	}()
	// ==========================================

	// 🔄 FALLBACK LOGIC -> Goes to Tier 2 (downloadAndSend)
	executeFallback := func() {
		stopAnim()
		mode := "video"
		if isAudio { mode = "audio" }
		downloadAndSend(client, v, targetUrl, mode, resolution)
	}



	// 🔄 Railway API band hai — seedha yt-dlp use karo
	fmt.Printf("🔄 Railway API unavailable — going directly to yt-dlp...\n")
	executeFallback()
}


// 2️⃣ TIER 2: seedha yt-dlp (vidssave API dead hai — TT/YT dono par analyze_failed)
func downloadAndSend(client *whatsmeow.Client, v *events.Message, targetUrl, mode string, optionalFormat ...string) {
	if !strings.Contains(targetUrl, "http") {
		replyMessage(client, v, "⚠️ Please provide a valid link.")
		return
	}
	resolution := ""
	if len(optionalFormat) > 0 {
		resolution = optionalFormat[0]
	}
	downloadViaYtDlp(client, v, targetUrl, mode == "audio", resolution)
}

func isTikTokURL(u string) bool {
	u = strings.ToLower(u)
	return strings.Contains(u, "tiktok.com")
}

// TikTok aksar Railway jaisi datacenter IP se yt-dlp ko block kar deta hai.
// Ye fallback public TikTok link ko tikwm API se resolve karke file lata hai,
// taake .tt sirf yt-dlp ke block honay par fail na ho. Private video is se
// bhi nahi aayegi — API error de to hum honest fail hi bhejte hain.
func tikwmMediaURL(ctx context.Context, candidate string, isAudio bool) (string, error) {
	form := url.Values{}
	form.Set("url", candidate)
	form.Set("hd", "1")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.tikwm.com/api/", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("tikwm status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Play   string `json:"play"`
			Wmplay string `json:"wmplay"`
			Hdplay string `json:"hdplay"`
			Music  string `json:"music"`
			Title  string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("tikwm json: %w", err)
	}
	mediaURL := parsed.Data.Hdplay
	if mediaURL == "" {
		mediaURL = parsed.Data.Play
	}
	if mediaURL == "" {
		mediaURL = parsed.Data.Wmplay
	}
	if isAudio && parsed.Data.Music != "" {
		mediaURL = parsed.Data.Music
	}
	if parsed.Code != 0 || mediaURL == "" {
		return "", fmt.Errorf("tikwm code=%d msg=%s", parsed.Code, parsed.Msg)
	}
	if strings.HasPrefix(mediaURL, "/") {
		mediaURL = "https://www.tikwm.com" + mediaURL
	}
	return mediaURL, nil
}

func downloadTikTokViaTikwm(targetUrl, outputPath string, isAudio bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// vt.tiktok.com wala short link tikwm aksar parse nahi karta, is liye
	// pehle redirect follow karke asli /video/ wala link nikaalne ki koshish
	// karo, phir dono link ek ek karke tikwm ko do.
	candidates := []string{targetUrl}
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetUrl, nil); err == nil {
		req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 13; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Mobile Safari/537.36")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			final := resp.Request.URL.String()
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if strings.Contains(final, "/video/") && final != targetUrl {
				candidates = []string{final, targetUrl}
				fmt.Printf("🔄 [TT-FALLBACK] short link expand ho gaya: %s\n", final)
			}
		}
	}

	var mediaURL string
	var lastErr error
	for _, candidate := range candidates {
		mediaURL, lastErr = tikwmMediaURL(ctx, candidate, isAudio)
		if lastErr == nil && mediaURL != "" {
			break
		}
		fmt.Printf("⚠️ [TT-FALLBACK] tikwm fail (%s): %v\n", candidate, lastErr)
	}
	if mediaURL == "" {
		return lastErr
	}

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
	if err != nil {
		return err
	}
	dlReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		return err
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		return fmt.Errorf("tikwm media status %d", dlResp.StatusCode)
	}
	ct := strings.ToLower(dlResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/json") {
		return fmt.Errorf("tikwm media unexpected content-type %s", ct)
	}
	out, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(dlResp.Body, 512<<20))
	closeErr := out.Close()
	if copyErr != nil {
		os.Remove(outputPath)
		return copyErr
	}
	if closeErr != nil {
		os.Remove(outputPath)
		return closeErr
	}
	if written < 10240 {
		os.Remove(outputPath)
		return fmt.Errorf("tikwm media too small: %d bytes", written)
	}
	fmt.Printf("✅ [TT-FALLBACK] tikwm downloaded %.2f MB\n", float64(written)/(1024*1024))
	return nil
}

// 3️⃣ TIER 3: YT-DLP FALLBACK (NEW FUNCTION)
func downloadViaYtDlp(client *whatsmeow.Client, v *events.Message, targetUrl string, isAudio bool, resolution ...string) {
	// ==========================================
	// 🌀 DYNAMIC REACTION ANIMATION
	// ==========================================
	doneAnim := make(chan bool)
	animating := true

	stopAnim := func() {
		if animating {
			close(doneAnim)
			animating = false
		}
	}
	defer stopAnim()

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		emojis := []string{"🤖", "⚙️", "🔧", "⏳"} // Thora different animation for yt-dlp
		i := 0
		for {
			select {
			case <-doneAnim:
				return
			case <-ticker.C:
				react(client, v, emojis[i%len(emojis)])
				i++
			}
		}
	}()
	// ==========================================

	// Unique ID file ke liye
	fileID := fmt.Sprintf("ytdlp_%d", time.Now().UnixNano())
	outputTemplate := fmt.Sprintf("./data/%s.%%(ext)s", fileID)

	height := "720"
	if len(resolution) > 0 {
		switch strings.TrimSuffix(resolution[0], "p") {
		case "144", "240", "360", "480", "720", "1080":
			height = strings.TrimSuffix(resolution[0], "p")
		}
	}
	formatArgs := "bv*[height<=" + height + "][ext=mp4]+ba[ext=m4a]/b[height<=" + height + "][ext=mp4]/bv*[height<=" + height + "]+ba/b[ext=mp4]/b"
	if isAudio {
		formatArgs = "ba[ext=m4a]/ba/b"
	}

	os.MkdirAll("./data", 0755)

	// Pehli try: purani format selection. Dusri try: bilkul simple format,
	// koi purana Android user-agent / youtube extractor-args nahi — TikTok
	// par wahi cheezein aksar block/format fail karwati hain.
	simpleFormat := "b[ext=mp4]/b/best"
	if isAudio {
		simpleFormat = "ba/b/best"
	}
	attempts := [][]string{
		{
			"--no-playlist", "--no-warnings", "--restrict-filenames",
			"--format", formatArgs,
			"--merge-output-format", "mp4",
			"--output", outputTemplate,
			targetUrl,
		},
		{
			// TikTok datacenter IP ko browser jaisi pehchan (TLS impersonate)
			// se aksar chor deta hai. Ye sahulat na ho to ye try foran fail
			// hogi aur agli plain try chalegi.
			"--no-playlist", "--no-warnings", "--restrict-filenames",
			"--impersonate", "chrome",
			"--format", simpleFormat,
			"--merge-output-format", "mp4",
			"--output", outputTemplate,
			targetUrl,
		},
		{
			"--no-playlist", "--no-warnings", "--restrict-filenames",
			"--format", simpleFormat,
			"--merge-output-format", "mp4",
			"--output", outputTemplate,
			targetUrl,
		},
	}
	if strings.Contains(strings.ToLower(targetUrl), "youtube.") || strings.Contains(strings.ToLower(targetUrl), "youtu.be") {
		attempts[0] = append([]string{"--extractor-args", "youtube:player_client=android,web"}, attempts[0]...)
	}
	if isAudio {
		for i := range attempts {
			attempts[i] = append([]string{"--extract-audio", "--audio-format", "mp3"}, attempts[i]...)
		}
	}

	var lastErr error
	var lastOut []byte
	downloaded := false
	for i, args := range attempts {
		// Adhoori file reh gayi ho to agli try se pehle saaf karo.
		if partial, _ := filepath.Glob(fmt.Sprintf("./data/%s.*", fileID)); len(partial) > 0 {
			for _, p := range partial {
				os.Remove(p)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		cmd := exec.CommandContext(ctx, "yt-dlp", args...)
		fmt.Printf("🚀 [YT-DLP] Try %d for URL: %s\n", i+1, targetUrl)
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil {
			downloaded = true
			break
		}
		lastErr, lastOut = err, out
		fmt.Printf("❌ [YT-DLP ERROR] try %d: %v\n%s\n", i+1, err, string(out))
	}

	if !downloaded && isTikTokURL(targetUrl) {
		ext := "mp4"
		if isAudio {
			ext = "mp3"
		}
		fallbackPath := fmt.Sprintf("./data/%s.%s", fileID, ext)
		fmt.Printf("🔄 [TT-FALLBACK] yt-dlp fail, tikwm try kar raha hoon: %s\n", targetUrl)
		if err := downloadTikTokViaTikwm(targetUrl, fallbackPath, isAudio); err != nil {
			fmt.Printf("❌ [TT-FALLBACK ERROR]: %v (yt-dlp last error: %v)\n%s\n", err, lastErr, string(lastOut))
		} else {
			downloaded = true
		}
	}

	if !downloaded {
		stopAnim()
		fmt.Printf("❌ [YT-DLP ERROR] all tries failed: %v\n%s\n", lastErr, string(lastOut))
		replyMessage(client, v, "❌ *Download Failed:* Platform ne server se download rok diya, fallback bhi fail ho gaya. Koi dusra public link try karo — private video nahi chalegi.")
		react(client, v, "❌")
		return
	}

	// چونکہ yt-dlp اپنی مرضی کی extension لگاتا ہے (mp4, webm, m4a), ہم fileGlob سے ڈھونڈیں گے
	matches, err := filepath.Glob(fmt.Sprintf("./data/%s.*", fileID))
	if err != nil || len(matches) == 0 {
		stopAnim()
		fmt.Printf("❌ [YT-DLP FILE ERROR]: File not found after download.\n")
		replyMessage(client, v, "❌ *Download Failed:* System could not process this link.")
		react(client, v, "❌")
		return
	}

	downloadedFile := matches[0] // پہلی میچ ہونے والی فائل
	defer os.Remove(downloadedFile)

	fileInfo, err := os.Stat(downloadedFile)
	if err != nil {
		stopAnim()
		replyMessage(client, v, "❌ *Download Failed:* Error reading file.")
		react(client, v, "❌")
		return
	}

	fileSize := fileInfo.Size()
	fmt.Printf("✅ [YT-DLP DOWNLOADED] File Size: %.2f MB\n", float64(fileSize)/(1024*1024))

	var filesToSend []string
	stopAnim()

	if fileSize > int64(MaxWhatsAppSize) && !isAudio {
		react(client, v, "✂️")
		parts, err := splitVideoSmart(downloadedFile, SafeMarginMB)
		if err != nil || len(parts) == 0 {
			filesToSend = append(filesToSend, downloadedFile)
		} else {
			filesToSend = parts
		}
	} else {
		filesToSend = append(filesToSend, downloadedFile)
	}

	react(client, v, "📤")

	title := "Downloaded Media" // yt-dlp se default title de rahe hain
	for i, filePath := range filesToSend {
		uploadAndSendFile(client, v, filePath, title, isAudio, i+1, len(filesToSend))
		if filePath != downloadedFile {
			os.Remove(filePath)
		}
	}

	react(client, v, "✅")
	fmt.Printf("🎉 [YT-DLP COMPLETED] Successfully sent to user.\n")
}


// ==========================================
// 📤 3. CORE UPLOAD & SEND FUNCTION
// ==========================================
func uploadAndSendFile(client *whatsmeow.Client, v *events.Message, filePath string, title string, isAudio bool, partNum int, totalParts int) {
	fileData, err := os.ReadFile(filePath)
	if err != nil { 
		fmt.Printf("❌ ReadFile failed: %v\n", err)
		return 
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	var mType whatsmeow.MediaType
	var mime string
	if isAudio { 
		mType = whatsmeow.MediaAudio; mime = "audio/mpeg" 
	} else { 
		if len(fileData) > 90*1024*1024 {
			mType = whatsmeow.MediaDocument; mime = "video/mp4"
		} else {
			mType = whatsmeow.MediaVideo; mime = "video/mp4"
		}
	}

	up, err := client.Upload(ctx, fileData, mType)
	if err != nil { 
		fmt.Printf("❌ Upload failed for part %d: %v\n", partNum, err)
		return 
	}

	var msg waProto.Message
	finalTitle := title
	if totalParts > 1 {
		finalTitle = fmt.Sprintf("%s (Part %d/%d)", title, partNum, totalParts)
	}

	if isAudio {
		msg.AudioMessage = &waProto.AudioMessage{
			URL:           proto.String(up.URL), 
			DirectPath:    proto.String(up.DirectPath), 
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String(mime), 
			FileLength:    proto.Uint64(uint64(len(fileData))), 
			PTT:           proto.Bool(false),
			FileSHA256:    up.FileSHA256,       
			FileEncSHA256: up.FileEncSHA256,    
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(v.Info.ID),
				Participant:   proto.String(v.Info.Sender.String()),
				QuotedMessage: v.Message,
			},
		}
	} else if mType == whatsmeow.MediaDocument {
		msg.DocumentMessage = &waProto.DocumentMessage{
			URL:           proto.String(up.URL), 
			DirectPath:    proto.String(up.DirectPath), 
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String(mime), 
			Title:         proto.String(finalTitle), 
			FileName:      proto.String(finalTitle + ".mp4"),
			FileLength:    proto.Uint64(uint64(len(fileData))), 
			Caption:       proto.String("✅ " + finalTitle),
			FileSHA256:    up.FileSHA256,       
			FileEncSHA256: up.FileEncSHA256,    
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(v.Info.ID),
				Participant:   proto.String(v.Info.Sender.String()),
				QuotedMessage: v.Message,
			},
		}
	} else {
		msg.VideoMessage = &waProto.VideoMessage{
			URL:           proto.String(up.URL), 
			DirectPath:    proto.String(up.DirectPath), 
			MediaKey:      up.MediaKey,
			Mimetype:      proto.String(mime), 
			Caption:       proto.String("✅ " + finalTitle), 
			FileLength:    proto.Uint64(uint64(len(fileData))),
			FileSHA256:    up.FileSHA256,       
			FileEncSHA256: up.FileEncSHA256,    
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(v.Info.ID),
				Participant:   proto.String(v.Info.Sender.String()),
				QuotedMessage: v.Message,
			},
		}
	}

	_, err = client.SendMessage(ctx, v.Info.Chat, &msg)
	if err != nil {
		fmt.Printf("❌ SendMessage Error: %v\n", err)
	}
}

// ==========================================
// ✂️ 4. SMART SPLIT FUNCTION (FFMPEG)
// ==========================================
func splitVideoSmart(inputPath string, targetMB float64) ([]string, error) {
	cmd := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", inputPath)
	out, err := cmd.Output()
	if err != nil { return nil, err }
	
	durationSec, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	
	info, _ := os.Stat(inputPath)
	totalSizeMB := float64(info.Size()) / (1024 * 1024)
	
	chunkDuration := (targetMB / totalSizeMB) * durationSec
	chunkDuration = chunkDuration * 0.95 // 5% Safe margin

	fmt.Printf("✂️ Splitting video. Total: %.2f MB, Target: %.2f MB, Chunk Time: %.0f sec\n", totalSizeMB, targetMB, chunkDuration)

	outputPattern := strings.Replace(inputPath, ".mp4", "_part%03d.mp4", 1)
	
	splitCmd := exec.Command("ffmpeg", 
		"-i", inputPath, 
		"-c", "copy",          
		"-map", "0", 
		"-f", "segment", 
		"-segment_time", fmt.Sprintf("%.0f", chunkDuration), 
		"-reset_timestamps", "1", 
		outputPattern,
	)

	if err := splitCmd.Run(); err != nil {
		return nil, err
	}

	baseName := strings.TrimSuffix(outputPattern, "%03d.mp4")
	files, _ := filepath.Glob(baseName + "*")
	return files, nil
}

// ==========================================
// 🎯 5. COMMAND HANDLERS & MENUS
// ==========================================
// ==========================================
// 📺 YOUTUBE SEARCH MENU (.yts)
// ==========================================
func handleYTS(client *whatsmeow.Client, v *events.Message, query string) {
	if query == "" { replyMessage(client, v, "❌ Example: `.yts atif aslam song`"); return }
	react(client, v, "🔍")

	// CombinedOutput یوز کر رہے ہیں تاکہ ایرر بھی پکڑ سکیں
	cmd := exec.CommandContext(context.Background(), "yt-dlp", "--no-warnings", "ytsearch5:"+query, "--flat-playlist", "--print", "%(title)s|||%(id)s")
	out, err := cmd.CombinedOutput()
	
	if err != nil { 
		// اگر سرچ فیل ہو تو ایرر منہ پر مارو
		errMsg := strings.TrimSpace(string(out))
		if len(errMsg) > 500 { errMsg = errMsg[:500] + "..." } // زیادہ لمبا ایرر ہو تو کاٹ دو
		
		fmt.Printf("❌ [YTS ERROR]: %v\nOutput: %s\n", err, errMsg)
		replyMessage(client, v, fmt.Sprintf("❌ *YouTube Search Error:*\n```\n%s\n```", errMsg))
		react(client, v, "❌")
		return 
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var results []SearchResult
	
	menuText := "❖ ── ✦ 𝗬𝗢𝗨𝗧𝗨𝗕𝗘 𝗦𝗘𝗔𝗥𝗖𝗛 ✦ ── ❖\n\n"
	icons := []string{"❶", "❷", "❸", "❹", "❺"}
	count := 0
	for _, line := range lines {
		parts := strings.Split(line, "|||")
		if len(parts) < 2 || count >= 5 { continue }
		
		title := strings.TrimSpace(parts[0])
		vidID := strings.TrimSpace(parts[1])
		results = append(results, SearchResult{Title: title, URL: "https://www.youtube.com/watch?v=" + vidID})
		
		menuText += fmt.Sprintf(" %s %s\n\n", icons[count], title)
		count++
	}

	if count == 0 { 
		replyMessage(client, v, "❌ *Error:* No videos found for this search.")
		react(client, v, "❌")
		return 
	}
	menuText += "↬ _Reply with a number (1-5)_"

	msgID := replyMessage(client, v, menuText)
	ytSearchCache[msgID] = MediaSession{Results: results, SenderID: v.Info.Sender.User}
}

// ==========================================
// 🎬 COMMAND: .video (Direct Video Search & Download)
// ==========================================
func handleVideoSearch(client *whatsmeow.Client, v *events.Message, query string) {
	if query == "" { replyMessage(client, v, "❌ Example: `.video atif aslam song`"); return }
	react(client, v, "🔍")

	// ہم نے --get-id کی جگہ وہی لاجک استعمال کی ہے جو handleYTS میں کام کر رہی ہے
	cmd := exec.Command("yt-dlp", "--no-warnings", "ytsearch1:"+query, "--flat-playlist", "--print", "id")
	out, err := cmd.CombinedOutput()
	
	if err != nil {
		errMsg := strings.TrimSpace(string(out))
		if len(errMsg) > 500 { errMsg = errMsg[:500] + "..." }
		
		fmt.Printf("❌ [VIDEO SEARCH ERROR]: %v\nOutput: %s\n", err, errMsg)
		replyMessage(client, v, fmt.Sprintf("❌ *Search Error:*\n```\n%s\n```", errMsg))
		react(client, v, "❌")
		return
	}

	// یہاں ہم صرف پہلی لائن (ID) نکال رہے ہیں تاکہ کوئی فالتو ٹیکسٹ نہ آئے
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		replyMessage(client, v, "❌ *Error:* No video found for this search.")
		react(client, v, "❌")
		return
	}

	vidID := strings.TrimSpace(lines[0])
	ytUrl := "https://www.youtube.com/watch?v=" + vidID
	
	// ڈاؤن لوڈنگ شروع کریں
	go downloadViaAPI(client, v, ytUrl, "360p", false)
}

// ==========================================
// 🎵 COMMAND: .play (Direct Audio Search & Download)
// ==========================================
func handlePlayMusic(client *whatsmeow.Client, v *events.Message, query string) {
	if query == "" { replyMessage(client, v, "❌ Example: `.play atif aslam song`"); return }
	react(client, v, "🔍")

	// یہاں بھی ہم نے --get-id کو ہٹا کر --print id کر دیا ہے
	cmd := exec.Command("yt-dlp", "--no-warnings", "ytsearch1:"+query, "--flat-playlist", "--print", "id")
	out, err := cmd.CombinedOutput()
	
	if err != nil {
		errMsg := strings.TrimSpace(string(out))
		if len(errMsg) > 500 { errMsg = errMsg[:500] + "..." }
		
		fmt.Printf("❌ [PLAY SEARCH ERROR]: %v\nOutput: %s\n", err, errMsg)
		replyMessage(client, v, fmt.Sprintf("❌ *Search Error:*\n```\n%s\n```", errMsg))
		react(client, v, "❌")
		return
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		replyMessage(client, v, "❌ *Error:* No audio found for this search.")
		react(client, v, "❌")
		return
	}

	vidID := strings.TrimSpace(lines[0])
	ytUrl := "https://www.youtube.com/watch?v=" + vidID

	// ڈاؤن لوڈنگ شروع کریں
	go downloadViaAPI(client, v, ytUrl, "mp3", true)
}

// ==========================================
// 🔗 HANDLE DIRECT YT LINK (اب یہ مینو دکھائے گا)
// ==========================================
func handleYTDirect(client *whatsmeow.Client, v *events.Message, ytUrl string) {
	if ytUrl == "" || !strings.Contains(ytUrl, "http") { replyMessage(client, v, "❌ Example: `.yt https://youtu.be/xxxx`"); return }
	// ڈائریکٹ ڈاؤن لوڈ کے بجائے اب یہ کوالٹی والا مینو کال کرے گا
	handleYTQualityMenu(client, v, ytUrl)
}

// ==========================================
// 📋 QUALITY MENU (تمام ریزولوشنز کے ساتھ)
// ==========================================
func handleYTQualityMenu(client *whatsmeow.Client, v *events.Message, ytUrl string) {
	menu := `❖ ── ✦ 𝗤𝗨𝗔𝗟𝗜𝗧𝗬 ✦ ── ❖

 ❶  144p  (Low)
 ❷  240p  (Low+)
 ❸  360p  (Normal)
 ❹  480p  (SD)
 ❺  720p  (HD)
 ❻  1080p (FHD)
 ❼  MP3   (Audio)

↬ _Reply with a number (1-7)_`

	msgID := replyMessage(client, v, menu)
	ytQualityCache[msgID] = YTDownloadState{Url: ytUrl, SenderID: v.Info.Sender.User}
}

// ==========================================
// 📥 HANDLE MENU REPLIES (لاجک اپ ڈیٹ)
// ==========================================
func HandleMenuReplies(client *whatsmeow.Client, v *events.Message, bodyClean string, qID string) bool {
    if HandleAIChatReply(client, v, bodyClean, qID) {
		return true
	}
	
	// YT Search Results Handle
	if session, ok := ytSearchCache[qID]; ok {
		if strings.Contains(v.Info.Sender.User, session.SenderID) {
			delete(ytSearchCache, qID)
			if idx, err := strconv.Atoi(bodyClean); err == nil && idx > 0 && idx <= len(session.Results) {
				handleYTQualityMenu(client, v, session.Results[idx-1].URL)
			}
			return true
		}
	}

	// Quality Selection Handle (نئی ریزولوشنز یہاں ایڈ کی ہیں)
	if state, ok := ytQualityCache[qID]; ok {
		if strings.Contains(v.Info.Sender.User, state.SenderID) {
			delete(ytQualityCache, qID)
			
			// میپ میں تمام آپشنز ترتیب سے ڈال دیے ہیں
			resMap := map[string]string{
				"1": "144p",
				"2": "240p",
				"3": "360p",
				"4": "480p",
				"5": "720p",
				"6": "1080p",
				"7": "mp3",
			}
			
			resConfig, exists := resMap[bodyClean]
			if !exists { resConfig = "360p" } // اگر یوزر غلط نمبر دے تو بائی ڈیفالٹ 360p
			
			go downloadViaAPI(client, v, state.Url, resConfig, resConfig == "mp3")
			return true
		}
	}

	// TikTok/Other Search Handle
	if session, ok := ttSearchCache[qID]; ok {
		if strings.Contains(v.Info.Sender.User, session.SenderID) {
			delete(ttSearchCache, qID)
			if idx, err := strconv.Atoi(bodyClean); err == nil && idx > 0 && idx <= len(session.Results) {
				go downloadViaAPI(client, v, session.Results[idx-1].URL, "mp4", false)
			}
			return true
		}
	}
	return false
}


// ==========================================
// 🎵 TIKTOK SEARCH MENU (Fixed JSON Parsing + New UI)
// ==========================================
func handleTTSearch(client *whatsmeow.Client, v *events.Message, query string) {
	if query == "" { replyMessage(client, v, "❌ Example: `.ttsearch funny cat`"); return }
	react(client, v, "🔍")

	// Python Script چلائیں
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "tiktok_search.py", query)
	out, err := cmd.CombinedOutput()
	
	// 🔥 DEBUG PRINT (دوسرے بوٹ میں بھی یہ لگا لو، زندگی آسان رہے گی)
	// fmt.Println(string(out))

	if err != nil {
		fmt.Printf("❌ [GO] Execution Error: %v\n", err)
		replyMessage(client, v, "❌ TikTok search fail ho gaya (TikTok ne block kiya). Direct link ke sath `.tt <link>` use karo.")
		react(client, v, "❌")
		return
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	lastLine := lines[len(lines)-1]

	var results []SearchResult
	
	// 1. صرف آخری لائن کو Parse کرنے کی کوشش کریں
	jsonErr := json.Unmarshal([]byte(lastLine), &results)
	
	// 2. Fallback *صرف* اس وقت چلائیں جب واقعی Parse Error ہو (len == 0 پر نہیں)
	if jsonErr != nil {
		if err2 := json.Unmarshal(out, &results); err2 != nil {
			fmt.Printf("❌ [GO] JSON Parse Error: %v\nRaw Output: %s\n", jsonErr, string(out))
			react(client, v, "❌")
			return
		}
	}

	// 3. اب اگر پارسنگ ہو گئی لیکن رزلٹ خالی ہے (جیسے IP بلاک یا کوئی ویڈیو نہ ملنا)
	if len(results) == 0 {
		fmt.Println("⚠️ [GO] No results found on TikTok.")
		replyMessage(client, v, "❌ No results found on TikTok.")
		return
	}

	// NEW ELEGANT DESIGN
	menuText := "❖ ── ✦ 𝗧𝗜𝗞𝗧𝗢𝗞 𝗦𝗘𝗔𝗥𝗖𝗛 ✦ ── ❖\n\n"
	icons := []string{"❶", "❷", "❸", "❹", "❺", "❻", "❼", "❽", "❾", "❿"}
	
	limit := len(results)
	if limit > 5 { limit = 5 }

	for i := 0; i < limit; i++ {
		menuText += fmt.Sprintf(" %s %s\n\n", icons[i], results[i].Title)
	}
	menuText += "↬ _Reply with a number_"

	// مینیو سینڈ کریں
	msgID := replyMessage(client, v, menuText)

	if msgID != "" {
		ttSearchCache[msgID] = MediaSession{Results: results[:limit], SenderID: v.Info.Sender.User}
	}
}



func handleTikTok(client *whatsmeow.Client, v *events.Message, args string) {
	if args == "" { replyMessage(client, v, "❌ Example: `.tt https://www.tiktok.com/@user/video/123`"); return }
	args = strings.TrimSpace(args)
	mode, isAudio, urlStr := "mp4", false, args
	
	parts := strings.Fields(args)
	if len(parts) > 1 && (strings.ToLower(parts[0]) == "a" || strings.ToLower(parts[0]) == "audio") {
		mode, isAudio, urlStr = "mp3", true, parts[1]
	}
	go downloadViaAPI(client, v, urlStr, mode, isAudio)
}

// 💎 پریمیم کارڈ میکر (ہیلپر)
// ==========================================
// 🌐 UNIVERSAL MEDIA DOWNLOADER (Silent Router)
// ==========================================
// ==========================================
// 🌐 UNIVERSAL MEDIA DOWNLOADER (Silent Router - Pure Link)
// ==========================================
func handleUniversalDownload(client *whatsmeow.Client, v *events.Message, url string, cmd string) {
	if url == "" {
		replyMessage(client, v, "❌ *Error:* Please provide a valid link.")
		return
	}

	// نوٹ: ہم یہاں لنک کو ایکسپینڈ نہیں کر رہے کیونکہ آپ کی API شارٹ لنکس سپورٹ کرتی ہے
	var emoji, mode string
	mode = "video" // ڈیفالٹ موڈ ویڈیو

	// کمانڈ کے حساب سے ایموجی اور موڈ کا فیصلہ
	switch cmd {
	case "fb", "facebook":
		emoji = "💙"
	case "ig", "insta", "instagram":
		emoji = "📸"
	case "tw", "x", "twitter":
		emoji = "🐦"
	case "pin", "pinterest":
		emoji = "📌"
	case "snap", "snapchat":
		emoji = "👻"
	case "reddit":
		emoji = "👽"
	case "dm", "dailymotion":
		emoji = "📺"
	case "sc", "soundcloud", "spotify", "apple", "applemusic", "deezer", "tidal", "mixcloud", "napster", "bandcamp":
		emoji = "🎵"
		mode = "audio"
	default:
		emoji = "🚀"
	}

	// 1. صرف ری ایکشن دیں (پروفیشنل لک کے لیے)
	react(client, v, emoji)

	// 2. ماسٹر ڈاؤنلوڈر کو اوریجنل لنک بھیج دیں
	go downloadAndSend(client, v, url, mode)
}

// extractVidsSaveURL سارا اسکریپنگ کا کام کرے گا
func extractVidsSaveURL(videoURL string, mode string) (string, string, error) {
	resolution := "mp4"
	if mode == "audio" {
		resolution = "mp3"
	}

	// 1. Parse API
	parseData := url.Values{}
	parseData.Set("auth", "20250901majwlqo")
	parseData.Set("domain", "api-ak.vidssave.com")
	parseData.Set("origin", "source")
	parseData.Set("link", videoURL)

	resp, err := http.PostForm("https://api.vidssave.com/api/contentsite_api/media/parse", parseData)
	if err != nil {
		return "", "", fmt.Errorf("parse API failed: %v", err)
	}
	defer resp.Body.Close()

	var parseResp map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&parseResp); err != nil {
		return "", "", fmt.Errorf("failed to decode parse JSON: %v", err)
	}

	data, ok := parseResp["data"].(map[string]interface{})
	if !ok {
		return "", "", fmt.Errorf("invalid parse response format")
	}
	title, _ := data["title"].(string)
	resources, _ := data["resources"].([]interface{})

	// Find resource content
	var resourceContent string
	for _, res := range resources {
		rMap, ok := res.(map[string]interface{})
		if !ok { continue }
		
		quality, _ := rMap["quality"].(string)
		format, _ := rMap["format"].(string)
		format = strings.ToLower(format)
		
		if resolution == "mp3" && format == "mp3" {
			resourceContent, _ = rMap["resource_content"].(string)
			break
		} else if strings.Contains(quality, resolution) || format == resolution {
			resourceContent, _ = rMap["resource_content"].(string)
			break
		}
	}

	// Default fallback
	if resourceContent == "" && len(resources) > 0 {
		rMap := resources[0].(map[string]interface{})
		resourceContent, _ = rMap["resource_content"].(string)
	}

	if resourceContent == "" {
		return "", "", fmt.Errorf("no suitable resource found")
	}

	// 2. Download Task API
	dlData := url.Values{}
	dlData.Set("auth", "20250901majwlqo")
	dlData.Set("domain", "api-ak.vidssave.com")
	dlData.Set("request", resourceContent)
	dlData.Set("no_encrypt", "1")

	dResp, err := http.PostForm("https://api.vidssave.com/api/contentsite_api/media/download", dlData)
	if err != nil {
		return "", "", fmt.Errorf("download task API failed: %v", err)
	}
	defer dResp.Body.Close()

	var dlResp map[string]interface{}
	json.NewDecoder(dResp.Body).Decode(&dlResp)
	taskData, ok := dlResp["data"].(map[string]interface{})
	if !ok {
		return "", "", fmt.Errorf("task_id not found")
	}
	taskID, _ := taskData["task_id"].(string)

	// 3. SSE Query (Wait for Success)
	queryURL := fmt.Sprintf("https://api.vidssave.com/sse/contentsite_api/media/download_query?auth=20250901majwlqo&domain=api-ak.vidssave.com&task_id=%s&download_domain=vidssave.com&origin=content_site", url.QueryEscape(taskID))
	
	sseResp, err := http.Get(queryURL)
	if err != nil {
		return "", "", fmt.Errorf("SSE query failed: %v", err)
	}
	defer sseResp.Body.Close()
	
	scanner := bufio.NewScanner(sseResp.Body)
	var downloadLink string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			var eventData map[string]interface{}
			json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &eventData)
			if eventData["status"] == "success" {
				downloadLink, _ = eventData["download_link"].(string)
				break
			}
		}
	}

	if downloadLink == "" {
		return "", "", fmt.Errorf("failed to get download link from SSE")
	}

	// 4. Follow Redirect to get final signed link
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse // Don't auto-follow
		},
	}
	redirReq, _ := http.NewRequest("GET", downloadLink, nil)
	redirResp, err := client.Do(redirReq)
	if err != nil {
		return "", "", fmt.Errorf("redirect request failed: %v", err)
	}
	defer redirResp.Body.Close()

	finalURL := redirResp.Header.Get("Location")
	if finalURL == "" {
		return "", "", fmt.Errorf("location header missing")
	}

	return title, finalURL, nil
}

func handleRVC(client *whatsmeow.Client, v *events.Message) {
	// 1. چیک کریں کہ صارف نے کسی میسج کا رپلائی کیا ہے یا نہیں
	contextInfo := v.Message.GetExtendedTextMessage().GetContextInfo()
	if contextInfo == nil || contextInfo.GetQuotedMessage() == nil {
		replyMessage(client, v, "❌ *Error:* Please reply to a voice or audio message with the command (e.g., .rvc)")
		return
	}

	quotedMsg := contextInfo.GetQuotedMessage()
	audioMsg := quotedMsg.GetAudioMessage()

	// 2. چیک کریں کہ رپلائی کیا گیا میسج واقعی آڈیو ہے
	if audioMsg == nil {
		replyMessage(client, v, "❌ *Error:* This command only works for audio or voice notes.")
		return
	}

	// 3. ٹارگٹ JID کا تعین (ڈیفالٹ کرنٹ چیٹ)
	targetJID := v.Info.Chat
	fullText := v.Message.GetExtendedTextMessage().GetText()
	args := strings.Split(strings.TrimSpace(fullText), " ")

	if len(args) > 1 {
		rawTarget := args[1]
		if strings.HasSuffix(rawTarget, "@g.us") {
			parsed, err := types.ParseJID(rawTarget)
			if err == nil {
				targetJID = parsed
			}
		} else {
			cleanNum := ""
			for _, r := range rawTarget {
				if r >= '0' && r <= '9' {
					cleanNum += string(r)
				}
			}
			if cleanNum != "" {
				targetJID = types.NewJID(cleanNum, types.DefaultUserServer)
			}
		}
	}

	// یہاں سے ملٹی تھریڈنگ (Goroutine) شروع ہوتی ہے
	go func(target types.JID, msg *events.Message) {
		// انتظار کا ری ایکشن (صرف اس تھریڈ کے لیے)
		react(client, v, "⏳")

		// 4. آڈیو ڈیٹا ڈاؤن لوڈ کریں
		audioData, err := client.Download(context.Background(), audioMsg)
		if err != nil {
			replyMessage(client, msg, fmt.Sprintf("❌ *Download Error:*\n```\n%v\n```", err))
			return
		}

		// 5. عارضی فائل نیمز (UnixNano کی وجہ سے ہر تھریڈ کی فائل الگ ہوگی)
		timestamp := time.Now().UnixNano()
		inOgg := fmt.Sprintf("in_%d.ogg", timestamp)
		inMp3 := fmt.Sprintf("in_%d.mp3", timestamp)
		downloadedMp3 := fmt.Sprintf("dl_%d.mp3", timestamp)
		finalOgg := fmt.Sprintf("final_%d.ogg", timestamp)

		// فائلیں خود بخود ڈیلیٹ ہوں گی جب یہ تھریڈ ختم ہوگا
		defer func() {
			os.Remove(inOgg)
			os.Remove(inMp3)
			os.Remove(downloadedMp3)
			os.Remove(finalOgg)
		}()

		// 6. اصل آڈیو سیو کریں
		os.WriteFile(inOgg, audioData, 0644)

		// 7. OGG کو MP3 میں بدلیں
		exec.Command("ffmpeg", "-i", inOgg, "-y", inMp3).Run()

		// 8. پائتھن انجن چلائیں (Isolated Process)
		cmd := exec.Command("python3", "rvc_engine.py", inMp3)
		var out bytes.Buffer
		var stderr bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &stderr
		err = cmd.Run()

		if err != nil {
			replyMessage(client, msg, fmt.Sprintf("❌ *API Processing Error:*\n```\n%v\n%s\n```", err, stderr.String()))
			return
		}

		// 9. رزلٹ یو آر ایل نکالیں
		output := out.String()
		var finalUrl string
		lines := strings.Split(output, "\n")
		for _, line := range lines {
			if strings.Contains(line, "RESULT_URL:") {
				finalUrl = strings.TrimSpace(strings.Replace(line, "RESULT_URL:", "", 1))
				break
			}
		}

		if finalUrl == "" {
			replyMessage(client, msg, "❌ *Error:* Wait For Update.")
			return
		}

		// 10. کنورٹ شدہ MP3 ڈاؤن لوڈ کریں
		resp, err := http.Get(finalUrl)
		if err != nil || resp.StatusCode != 200 {
			replyMessage(client, msg, "❌ *Fetch Error:* Failed to retrieve converted audio.")
			if resp != nil {
				resp.Body.Close()
			}
			return
		}

		dlFile, err := os.Create(downloadedMp3)
		if err != nil {
			replyMessage(client, msg, "❌ *System Error:* Could not create local file.")
			resp.Body.Close()
			return
		}
		io.Copy(dlFile, resp.Body)
		dlFile.Close()
		resp.Body.Close()

		// 11. واٹس ایپ وائس نوٹ فارمیٹ (Opus) میں واپس بدلیں
		exec.Command("ffmpeg", "-i", downloadedMp3, "-c:a", "libopus", "-b:a", "64k", "-vbr", "on", "-compression_level", "10", "-frame_duration", "60", "-y", finalOgg).Run()

		// 12. فائنل ڈیٹا ریڈ کریں
		finalData, err := os.ReadFile(finalOgg)
		if err != nil {
			replyMessage(client, msg, "❌ *Error:* Failed to read the processed audio file.")
			return
		}

		// 13. واٹس ایپ سرور پر اپلوڈ کریں
		uploaded, err := client.Upload(context.Background(), finalData, whatsmeow.MediaAudio)
		if err != nil {
			replyMessage(client, msg, "❌ *Upload Error:* Failed to upload to WhatsApp.")
			return
		}

		// 14. ٹارگٹ کو بطور وائس نوٹ (PTT) بھیجیں
		ptt := true
		client.SendMessage(context.Background(), target, &waProto.Message{
			AudioMessage: &waProto.AudioMessage{
				URL:           proto.String(uploaded.URL),
				DirectPath:    proto.String(uploaded.DirectPath),
				MediaKey:      uploaded.MediaKey,
				Mimetype:      proto.String("audio/ogg; codecs=opus"),
				FileEncSHA256: uploaded.FileEncSHA256,
				FileSHA256:    uploaded.FileSHA256,
				FileLength:    proto.Uint64(uint64(len(finalData))),
				Seconds:       audioMsg.Seconds,
				PTT:           &ptt,
			},
		})

		// کامیابی کا نشان
		react(client, v, "✅")

	}(targetJID, v) // گوروٹین کو ویری ایبلز پاس کریں
}
