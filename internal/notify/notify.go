package notify

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/smtp"
	"strings"
	"time"

	"synosqlbackup/internal/crypto"
	"synosqlbackup/internal/db"
)

// SMTPConfig holds email notification settings.
type SMTPConfig struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"`
	PasswordEnc string `json:"password_enc,omitempty"`
	HasPassword bool   `json:"has_password,omitempty"`
	From        string `json:"from"`
	To          string `json:"to"`
	UseTLS      bool   `json:"use_tls"`
}

// TelegramConfig holds Telegram Bot API notification settings.
type TelegramConfig struct {
	Enabled     bool   `json:"enabled"`
	BotToken    string `json:"bot_token,omitempty"`
	BotTokenEnc string `json:"bot_token_enc,omitempty"`
	HasToken    bool   `json:"has_token,omitempty"`
	ChatID      string `json:"chat_id"`
}

// WebhookConfig holds generic webhook notification settings.
type WebhookConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

// Event describes a backup/restore notification payload.
type Event struct {
	Title    string `json:"title"`
	Status   string `json:"status"` // completed | warning | failed | test
	Server   string `json:"server"`
	Database string `json:"database"`
	Message  string `json:"message"`
	Time     string `json:"time"`
}

// Dispatcher sends notifications over configured SMTP, Telegram, and Webhook channels.
type Dispatcher struct {
	store *db.Store
	vault *crypto.Vault
	http  *http.Client
}

func NewDispatcher(store *db.Store, vault *crypto.Vault) *Dispatcher {
	return &Dispatcher{
		store: store,
		vault: vault,
		http:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (d *Dispatcher) Send(ev Event) []error {
	if ev.Time == "" {
		ev.Time = time.Now().UTC().Format(time.RFC3339)
	}
	var errs []error

	var smtpCfg SMTPConfig
	if ok, _ := d.store.GetSetting("smtp_config", &smtpCfg); ok && smtpCfg.Enabled {
		pass, _ := d.vault.DecryptSecret(smtpCfg.PasswordEnc)
		if err := sendSMTP(smtpCfg, pass, ev); err != nil {
			errs = append(errs, fmt.Errorf("SMTP: %w", err))
		}
	}

	var tgCfg TelegramConfig
	if ok, _ := d.store.GetSetting("telegram_config", &tgCfg); ok && tgCfg.Enabled {
		tok, _ := d.vault.DecryptSecret(tgCfg.BotTokenEnc)
		if err := d.sendTelegram(tgCfg, tok, ev); err != nil {
			errs = append(errs, fmt.Errorf("Telegram: %w", err))
		}
	}

	var whCfg WebhookConfig
	if ok, _ := d.store.GetSetting("webhook_config", &whCfg); ok && whCfg.Enabled {
		if err := d.sendWebhook(whCfg, ev); err != nil {
			errs = append(errs, fmt.Errorf("Webhook: %w", err))
		}
	}
	return errs
}

func sendSMTP(cfg SMTPConfig, password string, ev Event) error {
	if cfg.Host == "" || cfg.To == "" || cfg.From == "" {
		return fmt.Errorf("missing SMTP host, from, or to address")
	}
	port := cfg.Port
	if port <= 0 {
		port = 587
	}
	addr := fmt.Sprintf("%s:%d", cfg.Host, port)
	subject := fmt.Sprintf("[SynoSQLBackup - %s] %s", strings.ToUpper(ev.Status), ev.Title)
	body := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\nServer: %s\r\nDatabase: %s\r\nStatus: %s\r\nTime: %s\r\n\r\n%s\r\n",
		cfg.From, cfg.To, subject, ev.Title, ev.Server, ev.Database, ev.Status, ev.Time, ev.Message)

	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, password, cfg.Host)
	}
	toList := strings.Split(cfg.To, ",")
	for i := range toList {
		toList[i] = strings.TrimSpace(toList[i])
	}

	if port == 465 && cfg.UseTLS {
		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: cfg.Host})
		if err != nil {
			return err
		}
		client, err := smtp.NewClient(conn, cfg.Host)
		if err != nil {
			return err
		}
		defer client.Close()
		if auth != nil {
			if err := client.Auth(auth); err != nil {
				return err
			}
		}
		if err := client.Mail(cfg.From); err != nil {
			return err
		}
		for _, rcpt := range toList {
			if err := client.Rcpt(rcpt); err != nil {
				return err
			}
		}
		wc, err := client.Data()
		if err != nil {
			return err
		}
		if _, err := wc.Write([]byte(body)); err != nil {
			return err
		}
		return wc.Close()
	}

	return smtp.SendMail(addr, auth, cfg.From, toList, []byte(body))
}

func (d *Dispatcher) sendTelegram(cfg TelegramConfig, token string, ev Event) error {
	if token == "" || cfg.ChatID == "" {
		return fmt.Errorf("missing Telegram bot token or chat ID")
	}
	text := fmt.Sprintf("🗄 *SynoSQLBackup* — `%s`\n*%s*\nServer: `%s`\nDB: `%s`\n%s\nTime: `%s`",
		strings.ToUpper(ev.Status), ev.Title, ev.Server, ev.Database, ev.Message, ev.Time)
	payload, _ := json.Marshal(map[string]any{
		"chat_id":    cfg.ChatID,
		"text":       text,
		"parse_mode": "Markdown",
	})
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	resp, err := d.http.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("telegram API returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (d *Dispatcher) sendWebhook(cfg WebhookConfig, ev Event) error {
	if cfg.URL == "" {
		return fmt.Errorf("missing webhook URL")
	}
	payload, _ := json.Marshal(ev)
	resp, err := d.http.Post(cfg.URL, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
