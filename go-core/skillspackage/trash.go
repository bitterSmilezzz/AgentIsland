package skillspackage

import (
	"errors"
	"os"
	"sort"
	"strings"
)

// trashPlan pins the record and its revision until the user confirms.
type trashPlan struct {
	id        string
	revision  string
	identity  os.FileInfo
	name      string
	expiresMS int64
}

// scanRecord reads an installation record: only the package directory and a
// small receipt are allowed, so extra entries are never moved implicitly.
func scanRecord(directory *os.File) (*Tree, error) {
	names, err := listNames(directory, recordLimit.nodes)
	if err != nil {
		return nil, errors.New("安装记录不可读")
	}
	for _, name := range names {
		if name != "package" && name != "receipt.json" {
			return nil, errors.New("安装记录含额外内容，保留原件；请先在本机核对")
		}
	}
	if entry, err := openChild(directory, "receipt.json", false); err == nil {
		info, statErr := entry.Stat()
		entry.Close()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return nil, errors.New("安装收据类型或大小不可核实，未移出")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("安装收据类型或大小不可核实，未移出")
	}
	if packageDir, err := openChild(directory, "package", true); err == nil {
		packageDir.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("安装记录结构在核对中变化，未移出")
	}
	tree, err := scanBounded(directory, recordLimit)
	if err != nil {
		return nil, err
	}
	for name, item := range tree.Nodes {
		if name == "receipt.json" && item.present && len(item.bytes) > 4096 {
			return nil, errors.New("安装记录结构在核对中变化，未移出")
		}
		if name == "package" && item.present {
			return nil, errors.New("安装记录结构在核对中变化，未移出")
		}
		if name != "package" && name != "receipt.json" && !strings.HasPrefix(name, "package/") {
			return nil, errors.New("安装记录结构在核对中变化，未移出")
		}
	}
	return &tree, nil
}

func (s *Store) TrashPreview(id string, now int64) (Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The id is judged first: a malformed id is a bad request on every platform,
	// and reporting it as "this platform is unsupported" would hide the input
	// error behind a capability limit.
	// A malformed id is a bad request on every platform, so it keeps its own
	// message: only the capability limit is reported as unsupported.
	if !validID(id) {
		return Preview{}, errors.New("本平台或记录标识不支持清理")
	}
	if !installAvailable() {
		return Preview{}, unsupportedPlatform()
	}
	for planID, plan := range s.plans {
		if plan.expiresMS < now {
			delete(s.plans, planID)
		}
	}
	for planID, plan := range s.trashPlans {
		if plan.expiresMS < now {
			delete(s.trashPlans, planID)
		}
	}
	if len(s.plans)+len(s.trashPlans) >= maxPendingPlans {
		return Preview{}, errors.New("待处理预览过多，请先取消旧预览")
	}
	home, err := openDirectory(s.home)
	if err != nil {
		return Preview{}, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	records, err := recordsRoot(home)
	if err != nil {
		return Preview{}, errors.New("技能文件不可读、已变化或为链接")
	}
	defer records.Close()
	directory, err := openChild(records, id, true)
	if err != nil {
		return Preview{}, errors.New("技能文件不可读、已变化或为链接")
	}
	defer directory.Close()
	tree, err := scanRecord(directory)
	if err != nil {
		return Preview{}, err
	}
	identity, err := directory.Stat()
	if err != nil {
		return Preview{}, errors.New("安装记录目录不可读")
	}
	name := "未核实的安装记录"
	if receipt, err := readReceipt(directory, id); err == nil {
		name = receipt.Name
	}
	planID, err := newUUID()
	if err != nil {
		return Preview{}, err
	}
	if now > int64(^uint64(0)>>1)-PlanTTL {
		return Preview{}, errors.New("时间不在支持范围")
	}
	expires := now + PlanTTL
	paths := make([]string, 0, len(tree.Nodes))
	for path := range tree.Nodes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	changes := make([]Change, 0, len(paths))
	for _, path := range paths {
		changes = append(changes, Change{Path: path, Kind: "moved"})
	}
	count := len(changes)
	if len(changes) > 100 {
		changes = changes[:100]
	}
	s.trashPlans[planID] = &trashPlan{id: id, revision: tree.Revision, identity: identity, name: name, expiresMS: expires}
	return Preview{PlanID: planID, Name: name, Action: "trash", Files: tree.Files, Bytes: tree.Bytes, Changes: changes, ChangeCount: count, ExpiresMS: expires, Notice: "记录与保留包将移入废纸篓，已安装技能及启停配置不变。此条恢复将移除，可在废纸篓手动取回；转移不释放磁盘空间。"}, nil
}

func (s *Store) Trash(planID string, now int64) (Applied, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plan := s.trashPlans[planID]
	if plan == nil {
		return Applied{}, errors.New("清理预览已失效，请重新核对记录")
	}
	if now > plan.expiresMS || now < plan.expiresMS-PlanTTL {
		return Applied{}, errors.New("清理预览到期或时钟变化，请重新预览")
	}
	home, err := openDirectory(s.home)
	if err != nil {
		return Applied{}, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	records, err := recordsRoot(home)
	if err != nil {
		return Applied{}, errors.New("恢复记录目录已变化")
	}
	defer records.Close()
	directory, err := openChild(records, plan.id, true)
	if err != nil {
		return Applied{}, errors.New("安装记录或保留包已变化，请重新预览；未移入废纸篓")
	}
	info, err := directory.Stat()
	if err != nil || plan.identity == nil || !os.SameFile(info, plan.identity) {
		return Applied{}, errors.New("安装记录或保留包已变化，请重新预览；未移入废纸篓")
	}
	tree, err := scanRecord(directory)
	if err != nil || tree.Revision != plan.revision {
		return Applied{}, errors.New("安装记录或保留包已变化，请重新预览；未移入废纸篓")
	}
	if err := ensureChildDir(home, ".Trash"); err != nil {
		return Applied{}, errors.New("废纸篓不可用或权限不足，记录仍保留；未改目标技能")
	}
	trash, err := openChild(home, ".Trash", true)
	if err != nil {
		return Applied{}, errors.New("废纸篓不可用或权限不足，记录仍保留；未改目标技能")
	}
	defer trash.Close()
	destinationID, err := newUUID()
	if err != nil {
		return Applied{}, err
	}
	destination := "AgentIsland-skill-record-" + destinationID
	if !verifyRecordsChain(s.home, records) {
		return Applied{}, errors.New("恢复记录目录链已变化，未移入废纸篓")
	}
	current, err := openChild(home, ".Trash", true)
	if err != nil || !sameDirectory(trash, current) {
		if current != nil {
			current.Close()
		}
		return Applied{}, errors.New("废纸篓目录身份已变化，未移入")
	}
	current.Close()
	if err := publishDirectory(records, plan.id, trash, destination, false); err != nil {
		return Applied{}, errors.New("移入废纸篓失败；记录保留，未改目标技能")
	}
	delete(s.trashPlans, planID)
	if !verifyRecordsChain(s.home, records) {
		return Applied{}, errors.New("记录已移出，但当前记录目录链已变化；请核对原件")
	}
	current, err = openChild(home, ".Trash", true)
	if err != nil || !sameDirectory(trash, current) {
		if current != nil {
			current.Close()
		}
		return Applied{}, errors.New("记录已移出，但当前废纸篓目录身份已变化；请核对原件")
	}
	current.Close()
	moved, err := openChild(trash, destination, true)
	if err != nil {
		return Applied{}, errors.New("记录已移入废纸篓，但读回不可用；请核对废纸篓与安装记录")
	}
	defer moved.Close()
	movedInfo, err := moved.Stat()
	movedTree, scanErr := scanRecord(moved)
	if err != nil || !os.SameFile(movedInfo, plan.identity) || scanErr != nil || movedTree.Revision != plan.revision {
		return Applied{}, errors.New("记录已移入废纸篓，但读回发现变化；请核对原件，不自动回移")
	}
	if leftover, err := openChild(records, plan.id, true); err == nil {
		leftover.Close()
		return Applied{}, errors.New("记录已移入废纸篓，但读回发现变化；请核对原件，不自动回移")
	}
	return Applied{ID: plan.id, Name: plan.name, Notice: "记录与保留包已移入废纸篓，目标技能及启停配置不变。可手动取回目录；应用内该条恢复已移除。"}, nil
}

func verifyRecordsChain(homePath string, records *os.File) bool {
	home, err := openDirectory(homePath)
	if err != nil {
		return false
	}
	defer home.Close()
	current, err := recordsRoot(home)
	if err != nil {
		return false
	}
	defer current.Close()
	return sameDirectory(records, current)
}
