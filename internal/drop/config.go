package drop

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRetentionDays = 7
	DefaultMaxBytes      = 20 << 30
	maxChunkBytes        = 1792 << 10 // 1.75 MiB, below the observed iOS XHR stall at 2 MiB.
	maxFiles             = 64
	maxTextBytes         = 256 << 10
	uploadLifetime       = 24 * time.Hour
)

type Config struct {
	DataDir       string
	WebDir        string
	Port          string
	LANHost       string
	RetentionDays int
	MaxBytes      int64
	AccessPIN     string
	UploadTrace   bool
}

func ConfigFromEnv() (Config, error) {
	get := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	positive := func(key, fallback string) (int64, error) {
		value, err := strconv.ParseInt(get(key, fallback), 10, 64)
		if err != nil || value < 1 {
			return 0, fmt.Errorf("%s must be a positive integer", key)
		}
		return value, nil
	}
	days, err := positive("RETENTION_DAYS", strconv.Itoa(DefaultRetentionDays))
	if err != nil || days > 36500 {
		return Config{}, fmt.Errorf("RETENTION_DAYS must be between 1 and 36500")
	}
	quota, err := positive("MAX_STORAGE_BYTES", strconv.FormatInt(DefaultMaxBytes, 10))
	if err != nil {
		return Config{}, err
	}
	port, err := positive("PORT", "8090")
	if err != nil || port > 65535 {
		return Config{}, fmt.Errorf("PORT must be between 1 and 65535")
	}
	host := strings.TrimSpace(get("LAN_HOST", "192.168.3.7"))
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if host == "" || (net.ParseIP(host) == nil && strings.ContainsAny(host, ":/\\?#@% \t\r\n")) {
		return Config{}, fmt.Errorf("LAN_HOST must be a hostname or IP")
	}
	return Config{
		DataDir: get("DATA_DIR", "data"), WebDir: get("WEB_DIR", "web/dist"),
		Port: strconv.FormatInt(port, 10), LANHost: host, RetentionDays: int(days),
		MaxBytes: quota, AccessPIN: os.Getenv("ACCESS_PIN"),
		UploadTrace: os.Getenv("UPLOAD_TRACE") == "1",
	}, nil
}
