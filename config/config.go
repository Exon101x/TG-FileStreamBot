package config

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/kelseyhightower/envconfig"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

// Config is an exported alias so other packages can build config values.
type Config = config

var ValueOf = &config{}

type allowedUsers []int64

func (au *allowedUsers) Decode(value string) error {
	if value == "" {
		return nil
	}
	ids := strings.Split(string(value), ",")
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		idInt, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return err
		}
		*au = append(*au, idInt)
	}
	return nil
}

type config struct {
	ApiID          int32        `envconfig:"API_ID" required:"true"`
	ApiHash        string       `envconfig:"API_HASH"`
	BotToken       string       `envconfig:"BOT_TOKEN"`
	LogChannelID   int64        `envconfig:"LOG_CHANNEL" required:"true"`
	Dev            bool         `envconfig:"DEV" default:"false"`
	Port           int          `envconfig:"PORT" default:"8080"`
	HostPort       int          `envconfig:"HOST_PORT"`
	Host           string       `envconfig:"HOST" default:""`
	HashLength     int          `envconfig:"HASH_LENGTH" default:"12"`
	HashSecret     string       `envconfig:"HASH_SECRET"`
	UseSessionFile bool         `envconfig:"USE_SESSION_FILE" default:"true"`
	UserSession    string       `envconfig:"USER_SESSION"`
	UsePublicIP    bool         `envconfig:"USE_PUBLIC_IP" default:"false"`
	AllowedUsers   allowedUsers `envconfig:"ALLOWED_USERS"`
	MultiTokens    []string

	// PublicIP is the public IP fetched at startup when UsePublicIP is true.
	PublicIP string

	// Persistence and link defaults.
	DBPath           string        `envconfig:"DB_PATH" default:"sessions/fsb.db"`
	LinkDefaultTTL   time.Duration `envconfig:"LINK_DEFAULT_TTL" default:"0s"`
	AllowLegacyLinks bool          `envconfig:"ALLOW_LEGACY_LINKS" default:"false"`

	// Access, quotas, admin API, and admin listener.
	OwnerIDs          allowedUsers `envconfig:"OWNER_IDS"`
	AdminIDs          allowedUsers `envconfig:"ADMIN_IDS"`
	DefaultDailyLinks int64        `envconfig:"DEFAULT_DAILY_LINKS" default:"0"`
	DefaultDailyBytes int64        `envconfig:"DEFAULT_DAILY_BYTES" default:"0"`
	AdminEnabled      bool         `envconfig:"ADMIN_ENABLED" default:"true"`
	AdminAPIToken     string       `envconfig:"ADMIN_API_TOKEN"`
	AdminListen       string       `envconfig:"ADMIN_LISTEN" default:""`
	AdminPprof        bool         `envconfig:"ADMIN_PPROF" default:"false"`
	SecureCookies     bool         `envconfig:"SECURE_COOKIES" default:"false"`

	// Proxy and rate limits.
	TrustedProxies       []string `envconfig:"TRUSTED_PROXIES"`
	RateLimitGlobalRPS   float64  `envconfig:"RATE_LIMIT_GLOBAL_RPS" default:"100"`
	RateLimitGlobalBurst int      `envconfig:"RATE_LIMIT_GLOBAL_BURST" default:"200"`
	RateLimitIPRPS       float64  `envconfig:"RATE_LIMIT_IP_RPS" default:"10"`
	RateLimitIPBurst     int      `envconfig:"RATE_LIMIT_IP_BURST" default:"20"`
	MaxActiveStreams     int      `envconfig:"MAX_ACTIVE_STREAMS" default:"64"`
	MaxStreamsPerIP      int      `envconfig:"MAX_STREAMS_PER_IP" default:"8"`

	// stream specific config
	StreamConcurrency int `envconfig:"STREAM_CONCURRENCY" default:"4"`
	StreamBufferCount int `envconfig:"STREAM_BUFFER_COUNT" default:"8"`
	StreamTimeoutSec  int `envconfig:"STREAM_TIMEOUT_SEC" default:"30"`
	StreamMaxRetries  int `envconfig:"STREAM_MAX_RETRIES" default:"3"`
	StreamCacheSizeMB int `envconfig:"STREAM_CACHE_SIZE_MB" default:"64"`
	StreamCacheTTLSec int `envconfig:"STREAM_CACHE_TTL_SEC" default:"600"`
}

var (
	botTokenRegex   = regexp.MustCompile(`^MULTI_TOKEN(\d+)=(.*)$`)
	requiredTimeout = 10 * time.Second
)

func (c *config) loadFromEnvFile(log *zap.Logger) {
	envPath := filepath.Clean("fsb.env")
	log.Sugar().Infof("Trying to load ENV vars from %s", envPath)
	err := godotenv.Load(envPath)
	if err != nil {
		if os.IsNotExist(err) {
			log.Sugar().Errorf("ENV file not found: %s", envPath)
			log.Sugar().Info("Please create fsb.env file")
			log.Sugar().Info("For more info, refer: https://github.com/EverythingSuckz/TG-FileStreamBot/tree/golang#setting-up-things")
			log.Sugar().Info("Please ignore this message if you are hosting it in a service like Heroku or other alternatives.")
		} else {
			log.Fatal("Unknown error while parsing env file.", zap.Error(err))
		}
	}
}

func SetFlagsFromConfig(cmd *cobra.Command) {
	cmd.Flags().Int32("api-id", 0, "Telegram API ID")
	cmd.Flags().String("api-hash", "", "Telegram API Hash")
	cmd.Flags().String("bot-token", "", "Telegram Bot Token")
	cmd.Flags().Int64("log-channel", 0, "Telegram Log Channel ID")
	cmd.Flags().Bool("dev", false, "Enable development mode")
	cmd.Flags().IntP("port", "p", 8080, "Server port")
	cmd.Flags().String("host", "", "Server host that will be included in links")
	cmd.Flags().Int("hash-length", 12, "Legacy stream hash length in links")
	cmd.Flags().Bool("use-session-file", true, "Use session files")
	cmd.Flags().String("user-session", "", "Pyrogram user session")
	cmd.Flags().Bool("use-public-ip", false, "Use public IP instead of local IP")
	cmd.Flags().String("multi-token-txt-file", "", "Multi token txt file (not implemented; ignored)")
	cmd.Flags().Int("stream-concurrency", 4, "Number of parallel block fetches")
	cmd.Flags().Int("stream-buffer-count", 8, "Number of blocks to prefetch")
	cmd.Flags().Int("stream-timeout-sec", 30, "Maximum time to wait for a single block (in seconds)")
	cmd.Flags().Int("stream-max-retries", 3, "Number of retry attempts for failed fetches")
}

func (c *config) loadConfigFromArgs(log *zap.Logger, cmd *cobra.Command) {
	setString := func(flagName, envName string) {
		if !cmd.Flags().Changed(flagName) {
			return
		}
		value, err := cmd.Flags().GetString(flagName)
		if err != nil {
			log.Warn("Failed to read flag", zap.String("flag", flagName), zap.Error(err))
			return
		}
		os.Setenv(envName, value)
	}
	setBool := func(flagName, envName string) {
		if !cmd.Flags().Changed(flagName) {
			return
		}
		value, err := cmd.Flags().GetBool(flagName)
		if err != nil {
			log.Warn("Failed to read flag", zap.String("flag", flagName), zap.Error(err))
			return
		}
		os.Setenv(envName, strconv.FormatBool(value))
	}
	setInt := func(flagName, envName string) {
		if !cmd.Flags().Changed(flagName) {
			return
		}
		value, err := cmd.Flags().GetInt(flagName)
		if err != nil {
			log.Warn("Failed to read flag", zap.String("flag", flagName), zap.Error(err))
			return
		}
		os.Setenv(envName, strconv.Itoa(value))
	}
	setInt32 := func(flagName, envName string) {
		if !cmd.Flags().Changed(flagName) {
			return
		}
		value, err := cmd.Flags().GetInt32(flagName)
		if err != nil {
			log.Warn("Failed to read flag", zap.String("flag", flagName), zap.Error(err))
			return
		}
		os.Setenv(envName, strconv.Itoa(int(value)))
	}
	setInt64 := func(flagName, envName string) {
		if !cmd.Flags().Changed(flagName) {
			return
		}
		value, err := cmd.Flags().GetInt64(flagName)
		if err != nil {
			log.Warn("Failed to read flag", zap.String("flag", flagName), zap.Error(err))
			return
		}
		os.Setenv(envName, strconv.FormatInt(value, 10))
	}

	setInt32("api-id", "API_ID")
	setString("api-hash", "API_HASH")
	setString("bot-token", "BOT_TOKEN")
	setInt64("log-channel", "LOG_CHANNEL")
	setBool("dev", "DEV")
	setInt("port", "PORT")
	setString("host", "HOST")
	setInt("hash-length", "HASH_LENGTH")
	setBool("use-session-file", "USE_SESSION_FILE")
	setString("user-session", "USER_SESSION")
	setBool("use-public-ip", "USE_PUBLIC_IP")
	if cmd.Flags().Changed("multi-token-txt-file") {
		log.Warn("--multi-token-txt-file is not implemented and is ignored")
	}
	setInt("stream-concurrency", "STREAM_CONCURRENCY")
	setInt("stream-buffer-count", "STREAM_BUFFER_COUNT")
	setInt("stream-timeout-sec", "STREAM_TIMEOUT_SEC")
	setInt("stream-max-retries", "STREAM_MAX_RETRIES")
}

// PublicPort returns the port clients use when the host port differs from the listen port.
func (c *config) PublicPort() int {
	if c.HostPort > 0 {
		return c.HostPort
	}
	return c.Port
}

func (c *config) setupEnvVars(log *zap.Logger, cmd *cobra.Command) error {
	c.loadFromEnvFile(log)
	c.loadConfigFromArgs(log, cmd)
	if err := envconfig.Process("", c); err != nil {
		return fmt.Errorf("parse env variables: %w", err)
	}
	if err := c.loadSecretFiles(); err != nil {
		return err
	}
	if c.Host != "" {
		c.Host = strings.TrimRight(c.Host, "/")
	}
	ip, ipErr := getIP(c.UsePublicIP)
	if ipErr != nil {
		log.Error("Error while getting IP", zap.Error(ipErr))
	}
	if c.Host == "" {
		c.Host = "http://" + net.JoinHostPort(ip, strconv.Itoa(c.PublicPort()))
		if c.UsePublicIP {
			if ipErr != nil {
				log.Sugar().Warn("Can't get public IP, using local IP")
			} else {
				c.PublicIP = ip
				log.Sugar().Warn("You are using a public IP, please be aware of the security risks while exposing your IP to the internet.")
				log.Sugar().Warn("Use 'HOST' variable to set a domain name")
			}
		}
		log.Sugar().Info("HOST not set, automatically set to " + c.Host)
	} else if c.UsePublicIP && ipErr == nil {
		c.PublicIP = ip
	}

	type tokenEntry struct {
		index int
		token string
	}
	var entries []tokenEntry
	for _, env := range os.Environ() {
		match := botTokenRegex.FindStringSubmatch(env)
		if match == nil {
			continue
		}
		token := strings.TrimSpace(match[2])
		if token == "" {
			continue
		}
		index, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		entries = append(entries, tokenEntry{index: index, token: token})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].index == entries[j].index {
			return entries[i].token < entries[j].token
		}
		return entries[i].index < entries[j].index
	})
	c.MultiTokens = make([]string, 0, len(entries))
	for _, entry := range entries {
		c.MultiTokens = append(c.MultiTokens, entry.token)
	}
	return nil
}

func (c *config) loadSecretFiles() error {
	secrets := []struct {
		fileEnv string
		target  *string
	}{
		{fileEnv: "API_HASH_FILE", target: &c.ApiHash},
		{fileEnv: "BOT_TOKEN_FILE", target: &c.BotToken},
		{fileEnv: "HASH_SECRET_FILE", target: &c.HashSecret},
		{fileEnv: "USER_SESSION_FILE", target: &c.UserSession},
		{fileEnv: "ADMIN_API_TOKEN_FILE", target: &c.AdminAPIToken},
	}
	for _, secret := range secrets {
		path := strings.TrimSpace(os.Getenv(secret.fileEnv))
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", secret.fileEnv, err)
		}
		value := strings.TrimSpace(string(data))
		if value == "" {
			return fmt.Errorf("%s is empty", secret.fileEnv)
		}
		*secret.target = value
	}
	return nil
}

func (c *config) Validate() error {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	if c.ApiID <= 0 {
		add("API_ID must be greater than 0")
	}
	if strings.TrimSpace(c.ApiHash) == "" {
		add("API_HASH is required")
	}
	if strings.TrimSpace(c.BotToken) == "" {
		add("BOT_TOKEN is required")
	}
	if c.LogChannelID <= 0 {
		add("LOG_CHANNEL must be a valid channel ID")
	}
	if c.Port < 1 || c.Port > 65535 {
		add("PORT must be between 1 and 65535")
	}
	if c.HostPort < 0 || c.HostPort > 65535 {
		add("HOST_PORT must be 0 or between 1 and 65535")
	}
	if err := validateBaseURL(c.Host); err != nil {
		add("HOST %s", err.Error())
	}
	if c.HashLength < 8 || c.HashLength > 32 {
		add("HASH_LENGTH must be between 8 and 32")
	}
	if strings.TrimSpace(c.DBPath) == "" {
		add("DB_PATH is required")
	}
	if c.LinkDefaultTTL < 0 {
		add("LINK_DEFAULT_TTL cannot be negative")
	}
	validateIDList := func(name string, ids []int64) {
		for _, id := range ids {
			if id <= 0 {
				add("%s must contain positive Telegram user IDs", name)
				return
			}
		}
	}
	validateIDList("ALLOWED_USERS", c.AllowedUsers)
	validateIDList("OWNER_IDS", c.OwnerIDs)
	validateIDList("ADMIN_IDS", c.AdminIDs)
	if c.DefaultDailyLinks < 0 {
		add("DEFAULT_DAILY_LINKS cannot be negative")
	}
	if c.DefaultDailyBytes < 0 {
		add("DEFAULT_DAILY_BYTES cannot be negative")
	}
	if c.AdminListen != "" {
		if err := validateListenAddr(c.AdminListen); err != nil {
			add("ADMIN_LISTEN %s", err.Error())
		}
	}
	c.validateTrustedProxies(add)
	validatePositiveFloat := func(name string, value float64) {
		if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
			add("%s must be a positive number", name)
		}
	}
	validatePositiveFloat("RATE_LIMIT_GLOBAL_RPS", c.RateLimitGlobalRPS)
	validatePositiveFloat("RATE_LIMIT_IP_RPS", c.RateLimitIPRPS)
	if c.RateLimitGlobalBurst < 1 {
		add("RATE_LIMIT_GLOBAL_BURST must be at least 1")
	}
	if c.RateLimitIPBurst < 1 {
		add("RATE_LIMIT_IP_BURST must be at least 1")
	}
	if c.MaxActiveStreams < 1 {
		add("MAX_ACTIVE_STREAMS must be at least 1")
	}
	if c.MaxStreamsPerIP < 1 {
		add("MAX_STREAMS_PER_IP must be at least 1")
	}
	if c.StreamConcurrency < 1 || c.StreamConcurrency > 32 {
		add("STREAM_CONCURRENCY must be between 1 and 32")
	}
	if c.StreamBufferCount < 1 || c.StreamBufferCount > 64 {
		add("STREAM_BUFFER_COUNT must be between 1 and 64")
	}
	if c.StreamTimeoutSec < 1 || c.StreamTimeoutSec > 600 {
		add("STREAM_TIMEOUT_SEC must be between 1 and 600")
	}
	if c.StreamMaxRetries < 1 || c.StreamMaxRetries > 10 {
		add("STREAM_MAX_RETRIES must be between 1 and 10")
	}
	if c.StreamCacheSizeMB < 0 || c.StreamCacheSizeMB > 4096 {
		add("STREAM_CACHE_SIZE_MB must be between 0 and 4096")
	}
	if c.StreamCacheTTLSec < 0 || c.StreamCacheTTLSec > 86400 {
		add("STREAM_CACHE_TTL_SEC must be between 0 and 86400")
	}

	if len(problems) > 0 {
		return fmt.Errorf("invalid config: %s", strings.Join(problems, "; "))
	}
	return nil
}

func validateBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("is not a valid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must start with http:// or https://")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("must include a host")
	}
	if u.User != nil {
		return errors.New("must not include a username or password")
	}
	if u.Path != "" {
		return errors.New("must not include a path")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must not include a query or fragment")
	}
	return nil
}

func validateListenAddr(raw string) error {
	_, portText, err := net.SplitHostPort(raw)
	if err != nil {
		return errors.New("must be in host:port form")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("must use a port between 1 and 65535")
	}
	return nil
}

func (c *config) validateTrustedProxies(add func(string, ...any)) {
	cleaned := make([]string, 0, len(c.TrustedProxies))
	for _, raw := range c.TrustedProxies {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if strings.Contains(value, "/") {
			if _, _, err := net.ParseCIDR(value); err != nil {
				add("TRUSTED_PROXIES entry %q is not a valid IP or CIDR", value)
				continue
			}
		} else if net.ParseIP(value) == nil {
			add("TRUSTED_PROXIES entry %q is not a valid IP or CIDR", value)
			continue
		}
		cleaned = append(cleaned, value)
	}
	c.TrustedProxies = cleaned
}

// LoadE loads and validates config and returns an error instead of exiting.
func LoadE(log *zap.Logger, cmd *cobra.Command) error {
	log = log.Named("Config")
	defer log.Info("Loaded config")
	if err := ValueOf.setupEnvVars(log, cmd); err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	ValueOf.LogChannelID = normalizeLogChannelID(log, ValueOf.LogChannelID)
	if err := ValueOf.Validate(); err != nil {
		return err
	}
	if ValueOf.AdminEnabled && len(ValueOf.OwnerIDs) == 0 {
		log.Warn("ADMIN_ENABLED is true but OWNER_IDS is empty; admin features are disabled")
	}
	return nil
}

func Load(log *zap.Logger, cmd *cobra.Command) {
	if err := LoadE(log, cmd); err != nil {
		log.Fatal("Invalid config", zap.Error(err))
	}
}

func getIP(public bool) (string, error) {
	var ip string
	var err error
	if public {
		ip, err = GetPublicIP()
	} else {
		ip, err = getInternalIP()
	}
	if err != nil {
		return "localhost", err
	}
	if ip == "" {
		return "localhost", nil
	}
	return ip, nil
}

// https://stackoverflow.com/a/23558495/15807350
func getInternalIP() (string, error) {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "", errors.New("no internet connection")
	}
	defer conn.Close()
	localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return "", errors.New("unexpected local address type")
	}
	return localAddr.IP.String(), nil
}

func GetPublicIP() (string, error) {
	client := &http.Client{Timeout: requiredTimeout}
	resp, err := client.Get("https://api.ipify.org?format=text")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("public IP service returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(body))
	if net.ParseIP(ip) == nil {
		return "", errors.New("invalid public IP response")
	}
	return ip, nil
}

func CheckPortAccessible(ip string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 3*time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	return true
}

func normalizeLogChannelID(log *zap.Logger, id int64) int64 {
	if id >= 0 {
		return id
	}
	raw := strconv.FormatInt(id, 10)
	if strings.HasPrefix(raw, "-100") && len(raw) > 4 {
		channelID, err := strconv.ParseInt(raw[4:], 10, 64)
		if err == nil {
			return channelID
		}
	}
	log.Warn("LOG_CHANNEL is negative but has no -100 channel prefix", zap.Int64("log_channel", id))
	return id
}
