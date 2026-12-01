// market-schema checks the supply market schema on hosts that skip startup migrations.
package main

import (
	"flag"
	"fmt"
	"log"

	"fanapi/internal/config"
	"fanapi/internal/db"
	"fanapi/internal/model"
)

func main() {
	apply := flag.Bool("apply", false, "synchronize the market listing table")
	flag.Parse()
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("cannot load config")
	}
	if err := db.Init(&cfg.DB, false); err != nil {
		log.Fatal("database unavailable")
	}
	defer db.Engine.Close()
	exists, err := db.Engine.IsTableExist(new(model.MarketListing))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("market_listings exists:", exists)
	if *apply {
		if err := db.Engine.Sync2(new(model.MarketListing)); err != nil {
			log.Fatal(err)
		}
	}
	for _, filter := range []string{"status = 'approved'", "user_id = -1 OR contractor = -1", "status IN ('pending','disputed')"} {
		var rows []model.MarketListing
		if err := db.Engine.Where(filter).Limit(1).Find(&rows); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println("public, mine and review queries passed")
}
