package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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
	ApiHash        string       `envconfig:"API_HASH" required:"true"`
	BotToken       string       `envconfig:"BOT_TOKEN" required:"true"`
	LogChannelID   int64        `envconfig:"LOG_CHANNEL" required:"true"`
	Dev            bool         `envconfig:"DEV" default:"false"`
	Port           int          `envconfig:"PORT" default:"8080"`
	HostPort       int          `envconfig:"HOST_PORT"`
	Host           string       `envconfig:"HOST" default:""`
	HashLength     int          `envconfig:"HASH_LENGTH" default:"6"`
	HashSecret     string       `envconfig:"HASH_SECRET"`
	UseSessionFile bool         `envconfig:"USE_SESSION_FILE" default:"true"`
	UserSession    string       `envconfig:"USER_SESSION"`
	UsePublicIP    bool         `envconfig:"USE_PUBLIC_IP" default:"false"`
	AllowedUsers   allowedUsers `envconfig:"ALLOWED_USERS"`
	MultiTokens    []string

	// PublicIP is the public IP fetched at startup when UsePublicIP is true.
	PublicIP string

	// stream specific config
	StreamConcurrency int `envconfig:"STREAM_CONCURRENCY" default:"4"`
	StreamBufferCount int `envconfig:"STREAM_BUFFER_COUNT" default:"8"`
	StreamTimeoutSec  int `envconfig:"STREAM_TIMEOUT_SEC" default:"30"`
	StreamMaxRetries  int `envconfig:"STREAM_MAX_RETRIES" default:"3"`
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
	cmd.Flags().Int("hash-length", 6, "Hash length in links")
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

func (c *config) setupEnvVars(log *zap.Logger, cmd *cobra.Command) {
	c.loadFromEnvFile(log)
	c.loadConfigFromArgs(log, cmd)
	err := envconfig.Process("", c)
	if err != nil {
		log.Fatal("Error while parsing env variables", zap.Error(err))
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
}

func Load(log *zap.Logger, cmd *cobra.Command) {
	log = log.Named("Config")
	defer log.Info("Loaded config")
	ValueOf.setupEnvVars(log, cmd)
	ValueOf.LogChannelID = normalizeLogChannelID(log, ValueOf.LogChannelID)
	if ValueOf.HashLength == 0 {
		log.Sugar().Info("HASH_LENGTH can't be 0, defaulting to 6")
		ValueOf.HashLength = 6
	}
	if ValueOf.HashLength > 32 {
		log.Sugar().Info("HASH_LENGTH can't be more than 32, changing to 32")
		ValueOf.HashLength = 32
	}
	if ValueOf.HashLength < 5 {
		log.Sugar().Info("HASH_LENGTH can't be less than 5, defaulting to 6")
		ValueOf.HashLength = 6
	}
	if ValueOf.StreamConcurrency <= 0 {
		log.Sugar().Info("STREAM_CONCURRENCY must be greater than 0, defaulting to 4")
		ValueOf.StreamConcurrency = 4
	}
	if ValueOf.StreamBufferCount <= 0 {
		log.Sugar().Info("STREAM_BUFFER_COUNT must be greater than 0, defaulting to 8")
		ValueOf.StreamBufferCount = 8
	}
	if ValueOf.StreamTimeoutSec <= 0 {
		log.Sugar().Info("STREAM_TIMEOUT_SEC must be greater than 0, defaulting to 30 seconds")
		ValueOf.StreamTimeoutSec = 30
	}
	if ValueOf.StreamMaxRetries <= 0 {
		log.Sugar().Info("STREAM_MAX_RETRIES must be greater than 0, defaulting to 3")
		ValueOf.StreamMaxRetries = 3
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
