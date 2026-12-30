package main

import (
	"fmt"
	"log"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// Database space bachao.
// NOTE: crm_media.created_at BIGINT hai (epoch seconds), timestamp nahi.
// Is liye NOW() - INTERVAL se compare karne wali query hamesha error deti thi
// aur cleanup kabhi chalta hi nahi tha — yahi wajah thi ke 500MB disk bhar
// gayi aur Postgres crash ho gaya (21 Dec 2026).
//
// Ab teen hifazatein hain:
//  1. 24 ghante se purani media delete.
//  2. Total media size 150MB se zyada ho to sab se purani media pehle delete,
//     jab tak size limit ke andar na aa jaye.
//  3. 14 din se purane messages delete.
const maxMediaBytes = 50 * 1024 * 1024 // 50MB

func cleanupOnce() {
	if CRMDB == nil {
		return
	}
	// 1. 24 ghante se purani media (created_at epoch seconds hai)
	if res, err := CRMDB.Exec("DELETE FROM crm_media WHERE created_at < EXTRACT(EPOCH FROM NOW()) - 24*3600"); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			log.Printf("🧹 Cleanup: %d purani media files delete", n)
		}
	} else {
		log.Printf("⚠️ Cleanup media delete error: %v", err)
	}

	// 2. Size limit: 150MB se zyada ho to purani media batch mein delete karo
	for i := 0; i < 50; i++ {
		var total int64
		if err := CRMDB.QueryRow("SELECT COALESCE(SUM(octet_length(data)), 0) FROM crm_media").Scan(&total); err != nil {
			log.Printf("⚠️ Cleanup size check error: %v", err)
			break
		}
		if total <= maxMediaBytes {
			break
		}
		res, err := CRMDB.Exec("DELETE FROM crm_media WHERE msg_id IN (SELECT msg_id FROM crm_media ORDER BY created_at ASC LIMIT 100)")
		if err != nil {
			log.Printf("⚠️ Cleanup size delete error: %v", err)
			break
		}
		if n, _ := res.RowsAffected(); n == 0 {
			break
		} else {
			log.Printf("🧹 Cleanup: size limit ke liye %d media files delete (total %d MB tha)", n, total/(1024*1024))
		}
	}

	// 3. 14 din se purane messages
	if res, err := CRMDB.Exec("DELETE FROM crm_messages WHERE timestamp < EXTRACT(EPOCH FROM NOW()) - 14*86400"); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			log.Printf("🧹 Cleanup: %d purane messages delete", n)
		}
	}
	CRMDB.Exec("VACUUM crm_media")
	CRMDB.Exec("VACUUM crm_messages")
}

func cleanupLoop() {
	for {
		time.Sleep(10 * time.Minute)
		cleanupOnce()
	}
}

func cleanupNow() {
	if CRMDB == nil {
		return
	}
	cleanupOnce()
	go cleanupLoop()
}

// .cleardb — owner command: saari saved media + messages ek saath saaf,
// aur VACUUM FULL se disk ki jagah asal mein wapas.
func handleClearDB(client *whatsmeow.Client, v *events.Message) {
	if CRMDB == nil {
		replyMessage(client, v, "❌ Database connected nahi hai.")
		return
	}
	var before int64
	CRMDB.QueryRow("SELECT pg_database_size(current_database())").Scan(&before)
	replyMessage(client, v, fmt.Sprintf("🧹 Database saaf kar raha hoon... (abhi %d MB hai)", before/(1024*1024)))
	for _, q := range []string{
		"TRUNCATE crm_media",
		"TRUNCATE crm_messages",
		"VACUUM FULL crm_media",
		"VACUUM FULL crm_messages",
	} {
		if _, err := CRMDB.Exec(q); err != nil {
			replyMessage(client, v, "❌ Clear fail: "+err.Error())
			return
		}
	}
	var after int64
	CRMDB.QueryRow("SELECT pg_database_size(current_database())").Scan(&after)
	replyMessage(client, v, fmt.Sprintf("✅ *Database saaf ho gayi!*\n📦 Pehle: %d MB\n📦 Ab: %d MB\n🗑️ Saari saved media aur messages delete.", before/(1024*1024), after/(1024*1024)))
}
