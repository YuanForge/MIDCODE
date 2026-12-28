package cache

import (
	"context"

	"fanapi/internal/config"

	"github.com/redis/go-redis/v9"
)

var Client *redis.Client

func Init(cfg *config.RedisConfig) error {
	client := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	})
	if err := client.Ping(context.Background()).Err(); err != nil {
		_ = client.Close()
		return err
	}
	Client = client
	return nil
}

// Close closes and clears the global Redis client if initialized.
func Close() {
	if Client != nil {
		_ = Client.Close()
		Client = nil
	}
}
