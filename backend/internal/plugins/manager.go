package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/zerodenet/zboard/backend/internal/adapters/persistence/menustore"
	"github.com/zerodenet/zboard/backend/internal/model"
	"github.com/zerodenet/zboard/backend/internal/security"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrConflict = errors.New("plugin changed; refresh and retry")
var ErrUnavailable = errors.New("plugin service unavailable")

type Manager struct {
	identityPresentation        map[string]identityPresentationEntry
	identityPresentationLoading map[string]chan struct{}
	tasks                       *pluginTaskRuntime
	db                          *gorm.DB
	identityTx                  IdentityTransactions
	cipher                      *security.CredentialCipher
	options                     Options
	fetch                       func(context.Context, string, int64) ([]byte, error)
	host                        string
	owner                       string
	epoch                       atomic.Uint64
	mu                          sync.Mutex
	sessionMu                   sync.RWMutex
	logsMu                      sync.RWMutex
	marketMu                    sync.Mutex
	processes                   map[string]*process
	logs                        map[string]*pluginLogBuffer
	marketReleases              map[string]marketReleaseCache
	sessions                    map[string]Session
	capabilityWindows           map[string]capabilityAdmissionWindow
	cancel                      context.CancelFunc
	done                        chan struct{}
	lost                        atomic.Bool
	leaseUntil                  atomic.Int64
	leaseErrors                 atomic.Uint64
	supervisorDone              chan struct{}
	closeOnce                   sync.Once
	restarts                    map[string]restartAttempt
	services                    HostServices
}

func (m *Manager) SetHostServices(services HostServices) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.services = services
}

type Installation struct {
	Admission Admission  `json:"admission"`
	Data      DataStatus `json:"data"`
	model.PluginInstallation
	Version       string                `json:"version"`
	Digest        string                `json:"digest"`
	Manifest      Manifest              `json:"manifest"`
	Compatibility Compatibility         `json:"compatibility"`
	Versions      []model.PluginVersion `json:"versions"`
}

func NewManager(db *gorm.DB, cipher *security.CredentialCipher, options Options, host string) (*Manager, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	for _, d := range []string{options.Directory, filepath.Join(options.Directory, "versions"), filepath.Join(options.Directory, "sockets")} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, err
		}
		info, err := os.Lstat(d)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("unsafe plugin directory")
		}
		if err := os.Chmod(d, 0700); err != nil {
			return nil, err
		}
	}
	m := &Manager{tasks: newPluginTaskRuntime(), db: db, cipher: cipher, options: options, fetch: fetchRemote, host: host, owner: uuid.NewString(), processes: map[string]*process{}, logs: map[string]*pluginLogBuffer{}, marketReleases: map[string]marketReleaseCache{}, sessions: map[string]Session{}, capabilityWindows: map[string]capabilityAdmissionWindow{}, done: make(chan struct{}), supervisorDone: make(chan struct{}), restarts: map[string]restartAttempt{}}
	now := time.Now().UTC()
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.PluginHostLease{ID: 1, Owner: "", ExpiresAt: now.Add(-time.Hour)}).Error; err != nil {
		return nil, err
	}
	res := db.Model(&model.PluginHostLease{}).Where("id = 1 AND expires_at < ?", now).Updates(map[string]any{"owner": m.owner, "epoch": gorm.Expr("epoch + 1"), "expires_at": now.Add(time.Minute)})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		// A standby console must remain available for core business even when
		// another host owns extension execution. It grants no plugin sessions.
		m.lost.Store(true)
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel = cancel
		go m.maintain(ctx)
		go m.supervise(ctx)
		return m, nil
	}
	var lease model.PluginHostLease
	if err := db.First(&lease, 1).Error; err != nil {
		return nil, err
	}
	m.epoch.Store(lease.Epoch)
	m.leaseUntil.Store(lease.ExpiresAt.UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	go m.maintain(ctx)
	go m.supervise(ctx)
	m.mu.Lock()
	recoveryErr := m.recover()
	if recoveryErr == nil {
		if err := m.prunePackageStorageLocked(); err != nil {
			log.Printf("plugin package cleanup after recovery: %v", err)
		}
	}
	m.mu.Unlock()
	if recoveryErr != nil {
		m.Close()
		return nil, recoveryErr
	}
	return m, nil
}
func (m *Manager) guard(tx *gorm.DB) error {
	if m.lost.Load() {
		return ErrUnavailable
	}
	now := time.Now().UTC()
	var lease model.PluginHostLease
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = 1 AND owner = ? AND epoch = ? AND expires_at > ?", m.owner, m.epoch.Load(), now).Take(&lease).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			m.lost.Store(true)
			return ErrUnavailable
		}
		return err
	}

	return nil
}
func (m *Manager) renew() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	until := now.Add(time.Minute)
	r := m.db.WithContext(ctx).Model(&model.PluginHostLease{}).Where("id = 1 AND owner = ? AND epoch = ? AND expires_at > ?", m.owner, m.epoch.Load(), now).Update("expires_at", until)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrUnavailable
	}
	m.leaseUntil.Store(until.UnixNano())
	return nil
}
func (m *Manager) maintain(ctx context.Context) {
	defer close(m.done)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.renewLease()
			ticks++
			if ticks%6 == 0 && !m.lost.Load() {
				m.mu.Lock()
				if err := m.prunePackageStorageLocked(); err != nil {
					log.Printf("periodic plugin package cleanup: %v", err)
				}
				m.mu.Unlock()
			}
		}
	}
}
func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.lost.Store(true)
		m.cancel()
		<-m.done
		<-m.supervisorDone
		m.tasks.reconcile.Lock()
		m.detachPluginTasks()
		m.tasks.reconcile.Unlock()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stopProcesses()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.db.WithContext(ctx).Model(&model.PluginHostLease{}).Where("id = 1 AND owner = ? AND epoch = ?", m.owner, m.epoch.Load()).Update("expires_at", time.Now().UTC().Add(-time.Second)).Error
	})
}
func (m *Manager) recover() error { return m.recoverWithContext(context.Background()) }
func (m *Manager) recoverWithContext(ctx context.Context) error {
	if err := m.db.Model(&model.PluginOperation{}).Where("state = ?", "running").Updates(map[string]any{"state": "interrupted", "message": "host restarted; committed configuration retained"}).Error; err != nil {
		return err
	}
	var rows []model.PluginInstallation
	if err := m.db.Find(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if r.State == "uninstalled" {
			continue
		}
		v, err := m.load(r.ID)
		if err != nil {
			return err
		}
		if err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := m.guard(tx); err != nil {
				return err
			}
			return registerMenuPages(tx, v.Manifest)
		}); err != nil {
			return err
		}
		if !r.Enabled && v.Admission.Accepted && !v.Data.MigrationRequired {
			continue
		}
		pack, err := m.packageFor(v)
		if err == nil {
			err = m.commitCandidate(ctx, r, pack, "host-recovery", nil)
		}
		if err != nil {
			m.processes[r.ID].close()
			delete(m.processes, r.ID)
			m.invalidate(r.ID)
			if updateErr := m.updateInstallation(r.ID, map[string]any{"generation": gorm.Expr("generation + 1"), "state": "failed", "last_error": err.Error()}); updateErr != nil {
				return updateErr
			}
		}
	}
	return nil
}
func (m *Manager) load(id string) (Installation, error) {
	var v Installation
	if err := m.db.First(&v.PluginInstallation, "id = ?", id).Error; err != nil {
		return v, err
	}
	var version model.PluginVersion
	if err := m.db.First(&version, "id = ?", v.VersionID).Error; err != nil {
		return v, err
	}
	if err := json.Unmarshal([]byte(version.Manifest), &v.Manifest); err != nil {
		return v, err
	}
	if v.Manifest.Surfaces == nil {
		v.Manifest.Surfaces = []string{}
	}
	if v.Manifest.Contributions.Pages == nil {
		v.Manifest.Contributions.Pages = []Page{}
	}
	v.Version = version.Version
	v.Digest = version.Digest
	v.Compatibility = v.Manifest.Compatibility(m.host)
	if err := m.loadAdmission(&v); err != nil {
		return v, err
	}
	if err := m.loadDataStatus(&v); err != nil {
		return v, err
	}
	err := m.db.Where("plugin_id = ?", id).Order("created_at desc").Limit(30).Find(&v.Versions).Error
	return v, err
}
func (m *Manager) List() ([]Installation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []model.PluginInstallation
	if err := m.db.Order("created_at desc").Limit(200).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Installation, 0, len(rows))
	for _, r := range rows {
		v, err := m.load(r.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
func (m *Manager) Operations(id string) ([]model.PluginOperation, error) {
	var out []model.PluginOperation
	err := m.db.Where("plugin_id = ?", id).Order("created_at desc").Limit(50).Find(&out).Error
	return out, err
}
func (m *Manager) newOperation(id, action, actor string) (model.PluginOperation, error) {
	op := model.PluginOperation{ID: uuid.NewString(), PluginID: id, Action: action, Actor: actor, State: "running", Message: ""}
	return op, m.db.Create(&op).Error
}
func (m *Manager) finish(op model.PluginOperation, err error) error {
	state, message := "succeeded", ""
	if err != nil {
		state, message = "failed", err.Error()
	}
	save := m.db.Model(&op).Updates(map[string]any{"state": state, "message": message}).Error
	return errors.Join(err, save)
}

// Fence every committed lifecycle transition against a replaced host.
func (m *Manager) updateInstallation(id string, values map[string]any) error {
	return m.db.Transaction(func(tx *gorm.DB) error {
		if err := m.guard(tx); err != nil {
			return err
		}
		if err := tx.Model(&model.PluginInstallation{}).Where("id = ?", id).Updates(values).Error; err != nil {
			return err
		}
		if values["state"] == "uninstalled" {
			return menustore.SyncPlugin(tx, id, nil)
		}
		return nil
	})
}
