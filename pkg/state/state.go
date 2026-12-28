package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// State represents the persistent state for a workspace.
// It includes information about the last active channel/chat.
type State struct {
	// LastChannel is the last channel used for communication
	LastChannel string `json:"last_channel,omitempty"`

	// LastChatID is the last chat ID used for communication
	LastChatID string `json:"last_chat_id,omitempty"`

	// LastChatType is the chat type of the last active conversation
	// (direct/group/channel). Proactive delivery must skip shared chats.
	LastChatType string `json:"last_chat_type,omitempty"`

	// Timestamp is the last time this state was updated
	Timestamp time.Time `json:"timestamp"`
}

// Manager manages persistent state with atomic saves.
type Manager struct {
	workspace string
	state     *State
	mu        sync.RWMutex

	// version increases on every in-memory update. persisted is the highest
	// version written to disk and is protected by saveMu, so a slow save cannot
	// overwrite a newer snapshot.
	version   uint64
	persisted uint64
	saveMu    sync.Mutex

	stateFile string
}

// NewManager creates a new state manager for the given workspace.
func NewManager(workspace string) *Manager {
	stateDir := filepath.Join(workspace, "state")
	stateFile := filepath.Join(stateDir, "state.json")
	oldStateFile := filepath.Join(workspace, "state.json")

	// Create state directory if it doesn't exist
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		logger.WarnCF("state", "failed to create state directory", map[string]any{
			"dir":   stateDir,
			"error": err.Error(),
		})
	}

	sm := &Manager{
		workspace: workspace,
		stateFile: stateFile,
		state:     &State{},
	}

	// Try to load from new location first
	if _, err := os.Stat(stateFile); os.IsNotExist(err) {
		// New file doesn't exist, try migrating from old location
		if data, err := os.ReadFile(oldStateFile); err == nil {
			if err := json.Unmarshal(data, sm.state); err == nil {
				// Migrate to new location
				sm.version = 1
				snapshot := *sm.state
				if err := sm.saveSnapshot(snapshot, sm.version); err != nil {
					logger.WarnCF("state", "failed to save state", map[string]any{
						"error": err.Error(),
					})
				}
				logger.InfoCF("state", "migrated state", map[string]any{
					"from": oldStateFile,
					"to":   stateFile,
				})
			}
		}
	} else {
		// Load from new location
		if err := sm.load(); err != nil {
			logger.WarnCF("state", "failed to load state", map[string]any{
				"error": err.Error(),
			})
		}
	}

	return sm
}

// updateState mutates the in-memory state under mu, then persists a snapshot
// outside mu so file I/O never blocks readers or other writers.
func (sm *Manager) updateState(apply func(*State)) error {
	sm.mu.Lock()
	apply(sm.state)
	sm.state.Timestamp = time.Now()
	sm.version++
	version := sm.version
	snapshot := *sm.state
	sm.mu.Unlock()

	// Atomic save using temp file + rename
	if err := sm.saveSnapshot(snapshot, version); err != nil {
		return fmt.Errorf("failed to save state atomically: %w", err)
	}

	return nil
}

// SetLastChannel atomically updates the last channel and saves the state.
// This method uses a temp file + rename pattern for atomic writes,
// ensuring that the state file is never corrupted even if the process crashes.
func (sm *Manager) SetLastChannel(channel string) error {
	return sm.updateState(func(s *State) {
		s.LastChannel = channel
	})
}

// SetLastChatID atomically updates the last chat ID and saves the state.
func (sm *Manager) SetLastChatID(chatID string) error {
	return sm.updateState(func(s *State) {
		s.LastChatID = chatID
	})
}

// SetLastChatType atomically updates the last chat type and saves the state.
func (sm *Manager) SetLastChatType(chatType string) error {
	return sm.updateState(func(s *State) {
		s.LastChatType = chatType
	})
}

// GetLastChannel returns the last channel from the state.
func (sm *Manager) GetLastChannel() string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state.LastChannel
}

// GetLastChatID returns the last chat ID from the state.
func (sm *Manager) GetLastChatID() string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state.LastChatID
}

// GetTimestamp returns the timestamp of the last state update.
func (sm *Manager) GetTimestamp() time.Time {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state.Timestamp
}

// GetLastChatType returns the last chat type from the state.
func (sm *Manager) GetLastChatType() string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state.LastChatType
}

// LastSnapshot returns the last inbound target and chat type from one atomic
// snapshot so callers do not mix generations of state.
func (sm *Manager) LastSnapshot() (lastChannel, lastChatID, lastChatType string) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state.LastChannel, sm.state.LastChatID, sm.state.LastChatType
}

// saveSnapshot writes snapshot using temp file + rename if version is newer than
// the last version persisted. saveMu serializes file writes and guarantees a
// caller returns only after its version (or a newer one) is on disk.
func (sm *Manager) saveSnapshot(snapshot State, version uint64) error {
	sm.saveMu.Lock()
	defer sm.saveMu.Unlock()

	if version <= sm.persisted {
		return nil
	}

	// Use unified atomic write utility with explicit sync for flash storage reliability.
	// Using 0o600 (owner read/write only) for secure default permissions.
	data, err := json.MarshalIndent(&snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal state: %w", err)
	}

	if err := fileutil.WriteFileAtomic(sm.stateFile, data, 0o600); err != nil {
		return err
	}

	sm.persisted = version
	return nil
}

// load loads the state from disk.
func (sm *Manager) load() error {
	data, err := os.ReadFile(sm.stateFile)
	if err != nil {
		// File doesn't exist yet, that's OK
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read state file: %w", err)
	}

	if err := json.Unmarshal(data, sm.state); err != nil {
		return fmt.Errorf("failed to unmarshal state: %w", err)
	}

	return nil
}
