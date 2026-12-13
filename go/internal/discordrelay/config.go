// Package discordrelay is a deterministic, zero-model-token Discord relay for
// firstmate: captain-only capture into bin/fm-inbox.sh, threaded replies,
// urgent alerts and an unanswered-question reminder.
package discordrelay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// Config is read from config/discord-relay.json.
type Config struct {
	Enabled   bool   `json:"enabled"`
	ChannelID string `json:"channel_id"`
	OwnerID   string `json:"owner_id"`
	StateDir  string `json:"state_dir"`
	// StatusEvents feeds firstmate's status records to the relay (see Feed).
	StatusEvents bool `json:"status_events,omitempty"`
	// DigestMinutes is how long routine events collect; 0 means 10.
	DigestMinutes int `json:"digest_minutes,omitempty"`
	// AwayAlerts posts what needs the captain, and mentions him, while the away
	// posture is recorded, even when StatusEvents is off.
	AwayAlerts bool `json:"away_alerts,omitempty"`
	// ReminderMinutes is the wait before each reminder; 0 means 1.
	ReminderMinutes int `json:"reminder_minutes,omitempty"`
	// MaxReminders caps the reminders per alert; 0 means 3.
	MaxReminders int `json:"max_reminders,omitempty"`
}

func validSnowflake(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == id
}

// LoadConfig reads and validates a config file.
func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return c, fmt.Errorf("config %s: expected a JSON object", path)
	}
	fields := map[string]any{
		"enabled": &c.Enabled, "channel_id": &c.ChannelID,
		"owner_id": &c.OwnerID, "state_dir": &c.StateDir,
		"status_events": &c.StatusEvents, "digest_minutes": &c.DigestMinutes,
		"away_alerts": &c.AwayAlerts, "reminder_minutes": &c.ReminderMinutes,
		"max_reminders": &c.MaxReminders,
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return c, fmt.Errorf("config %s: %w", path, err)
		}
		name := key.(string)
		field, ok := fields[name]
		if !ok {
			return c, fmt.Errorf("config %s: unknown or duplicate field %q", path, name)
		}
		delete(fields, name)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return c, fmt.Errorf("config %s field %q: %w", path, name, err)
		}
		if bytes.Equal(value, []byte("null")) {
			return c, fmt.Errorf("config %s field %q: null is not allowed", path, name)
		}
		if err := json.Unmarshal(value, field); err != nil {
			return c, fmt.Errorf("config %s field %q: %w", path, name, err)
		}
	}
	if _, err := dec.Token(); err != nil {
		return c, fmt.Errorf("config %s: %w", path, err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return c, fmt.Errorf("config %s: expected exactly one JSON object", path)
	}
	return c, c.Validate()
}

// Validate refuses unsafe or incomplete settings.
func (c *Config) Validate() error {
	if !validSnowflake(c.ChannelID) {
		return errors.New("channel_id must be a Discord snowflake")
	}
	if !validSnowflake(c.OwnerID) {
		return errors.New("owner_id must be a Discord snowflake")
	}
	if !filepath.IsAbs(c.StateDir) {
		return errors.New("state_dir must be an absolute path")
	}
	if c.DigestMinutes < 0 || c.DigestMinutes > 24*60 {
		return errors.New("digest_minutes must be between 1 and 1440, or 0 for the default")
	}
	if c.ReminderMinutes < 0 || c.ReminderMinutes > 24*60 {
		return errors.New("reminder_minutes must be between 1 and 1440, or 0 for the default")
	}
	if c.MaxReminders < 0 || c.MaxReminders > 20 {
		return errors.New("max_reminders must be between 1 and 20, or 0 for the default")
	}
	return nil
}
