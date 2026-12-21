package main

import (
	"log"
	"time"
)

// Database space bachao: purani media (2 din se purani) aur
// purane messages (14 din se purane) saaf karo.
func cleanupLoop() {
	for {
		time.Sleep(10 * time.Minute)
		if CRMDB == nil {
			continue
		}
		if res, err := CRMDB.Exec("DELETE FROM crm_media WHERE created_at < NOW() - INTERVAL '2 days'"); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				log.Printf("🧹 Cleanup: %d purani media files delete", n)
			}
		}
		if res, err := CRMDB.Exec("DELETE FROM crm_messages WHERE timestamp < EXTRACT(EPOCH FROM NOW()) - 14*86400"); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				log.Printf("🧹 Cleanup: %d purane messages delete", n)
			}
		}
		CRMDB.Exec("VACUUM crm_media")
		CRMDB.Exec("VACUUM crm_messages")
	}
}

func cleanupNow() {
	if CRMDB == nil {
		return
	}
	// Pehli dafa foran saaf karo taake bhari hui disk khali ho
	if res, err := CRMDB.Exec("DELETE FROM crm_media WHERE created_at < NOW() - INTERVAL '6 hours'"); err == nil {
		n, _ := res.RowsAffected()
		log.Printf("🧹 Startup cleanup: %d media files delete", n)
	}
	CRMDB.Exec("VACUUM crm_media")
	go cleanupLoop()
}
