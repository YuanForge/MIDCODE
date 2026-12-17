// session-schema applies the additive login migration without running unrelated seeds.
package main

import (
	"fanapi/internal/config"
	"fanapi/internal/db"
	"flag"
	"log"
)

func main() {
	apply := flag.Bool("apply", false, "install browser sessions and agreement records")
	flag.Parse()
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("configuration unavailable")
	}
	if err = db.Init(&cfg.DB, false); err != nil {
		log.Fatal("database unavailable")
	}
	defer db.Engine.Close()
	if *apply {
		if err = db.EnsureWebSessions(); err != nil {
			log.Fatal(err)
		}
	}
	if _, err = db.Engine.QueryString("SELECT u.session_version,s.refresh_hash,a.accepted_at FROM users u,web_sessions s,user_agreements a LIMIT 0"); err != nil {
		log.Fatal(err)
	}
	log.Print("session schema ready")
}
