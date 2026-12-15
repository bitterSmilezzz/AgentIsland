package managedrun

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SlotStore persists one SlotRegistry snapshot so slot leases survive a
// restart. It is a storage layer only: no product dispatch is wired to it yet.
// The version counter is stored with the leases so a late release from before
// the restart cannot collide with a fresh lease.

const (
	slotStoreFile = "slot-registry.json"
	maxSlotBytes  = 1 << 20
)

var (
	SlotStoreReadableErr = errors.New("slot_store_unreadable")
	SlotStoreCorruptErr  = errors.New("slot_store_corrupt")
	SlotStoreWriteErr    = errors.New("slot_store_write_failed")
)

type slotStoreWire struct {
	Pools map[string]slotPoolWire `json:"pools"`
}

type slotPoolWire struct {
	MaxConcurrency int               `json:"max_concurrency"`
	Used           int               `json:"used"`
	VersionCounter uint64            `json:"version_counter"`
	Leases         map[string]uint64 `json:"leases"`
}

func (r *SlotRegistry) snapshot() slotStoreWire {
	w := slotStoreWire{Pools: map[string]slotPoolWire{}}
	for name, pool := range r.poolName {
		leases := map[string]uint64{}
		for task, v := range pool.leases {
			leases[task] = v
		}
		w.Pools[name] = slotPoolWire{
			MaxConcurrency: pool.maxConcurrency,
			Used:           pool.used,
			VersionCounter: pool.versionCounter,
			Leases:         leases,
		}
	}
	return w
}

func validateSlotWire(w slotStoreWire) error {
	if w.Pools == nil {
		return SlotStoreCorruptErr
	}
	for name, p := range w.Pools {
		if strings.TrimSpace(name) == "" || p.MaxConcurrency < 0 {
			return SlotStoreCorruptErr
		}
		if p.Used != len(p.Leases) {
			return SlotStoreCorruptErr
		}
		for task, version := range p.Leases {
			if strings.TrimSpace(task) == "" || version == 0 || version > p.VersionCounter {
				return SlotStoreCorruptErr
			}
		}
	}
	return nil
}

func registryFromWire(w slotStoreWire) *SlotRegistry {
	r := NewSlotRegistry()
	for name, p := range w.Pools {
		leases := map[string]uint64{}
		for task, v := range p.Leases {
			leases[task] = v
		}
		r.poolName[name] = &slotPool{
			maxConcurrency: p.MaxConcurrency,
			used:           p.Used,
			leases:         leases,
			versionCounter: p.VersionCounter,
		}
	}
	return r
}

// Save writes the registry atomically. Callers serialise access.
func (r *SlotRegistry) Save(root string) error {
	if r == nil {
		return SlotStoreWriteErr
	}
	w := r.snapshot()
	if err := validateSlotWire(w); err != nil {
		return err
	}
	payload, err := json.Marshal(w)
	if err != nil {
		return SlotStoreWriteErr
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return SlotStoreWriteErr
	}
	target := filepath.Join(root, slotStoreFile)
	err = atomicReplace(target, payload, func(staged []byte) error {
		var back slotStoreWire
		if err := json.Unmarshal(staged, &back); err != nil {
			return SlotStoreCorruptErr
		}
		return validateSlotWire(back)
	})
	if err != nil {
		return SlotStoreWriteErr
	}
	return nil
}

// LoadSlotRegistry reads a saved registry. A missing file is an empty registry
// (fresh installation); an unreadable or corrupt file is refused rather than
// silently reset to zero leases.
func LoadSlotRegistry(root string) (*SlotRegistry, error) {
	path := filepath.Join(root, slotStoreFile)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return NewSlotRegistry(), nil
	}
	if err != nil {
		return nil, SlotStoreReadableErr
	}
	if info.Size() > maxSlotBytes {
		return nil, SlotStoreReadableErr
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, SlotStoreReadableErr
	}
	var w slotStoreWire
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, SlotStoreCorruptErr
	}
	if err := validateSlotWire(w); err != nil {
		return nil, err
	}
	return registryFromWire(w), nil
}
