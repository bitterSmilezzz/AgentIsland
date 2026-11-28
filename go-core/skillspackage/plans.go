package skillspackage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
)

const (
	// MaxRecords matches the Rust recovery record cap.
	MaxRecords = 100
	// PlanTTL is how long a preview stays confirmable.
	PlanTTL         = int64(5 * 60 * 1000)
	maxPendingPlans = 16
)

type sourceKind uint8

const (
	sourceFromDirectory sourceKind = iota
	sourceFromTool
	sourceFromEdited
)

// sourceLocation pins one source directory: a chosen folder, or a skill from
// the inventory whose identity was verified while listing it.
type sourceLocation struct {
	kind      sourceKind
	path      string
	tool      Tool
	name      string
	directory os.FileInfo
	before    string
	content   []byte
}

type plan struct {
	target    Tool
	source    sourceLocation
	revision  string
	before    *string
	name      string
	expiresMS int64
}

func (s *Store) sourceTree(home *os.File, source sourceLocation) (Tree, error) {
	if source.kind == sourceFromDirectory {
		directory, err := openDirectory(source.path)
		if err != nil {
			return Tree{}, errors.New("目录不可读或为链接，未修改文件")
		}
		defer directory.Close()
		return scanDirectory(directory)
	}
	if source.kind != sourceFromTool && source.kind != sourceFromEdited {
		return Tree{}, errors.New("来源技能不可核实，请刷新清单")
	}
	root, err := skillsRoot(home, source.tool)
	if err != nil {
		return Tree{}, errors.New("来源工具目录已变化")
	}
	defer root.Close()
	directory, err := openChild(root, source.name, true)
	if err != nil {
		return Tree{}, errors.New("技能文件不可读、已变化或为链接")
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || source.directory == nil || !os.SameFile(info, source.directory) {
		return Tree{}, errors.New("来源目录身份已变化，请刷新清单")
	}
	tree, err := scanDirectory(directory)
	if err != nil {
		return Tree{}, err
	}
	if source.kind == sourceFromEdited {
		if tree.Revision != source.before {
			return Tree{}, errors.New("技能包在编辑期间已变化，请保留草稿后重新读取")
		}
		if err := replaceSkill(&tree, source.content); err != nil {
			return Tree{}, err
		}
	}
	return tree, nil
}

func (s *Store) existing(home *os.File, target Tool, name string) (*Tree, error) {
	root, err := skillsRoot(home, target)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	directory, err := openChild(root, name, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("技能文件不可读、已变化或为链接")
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil {
		return nil, errors.New("技能文件信息不可读")
	}
	tree, err := scanDirectory(directory)
	if err != nil {
		return nil, err
	}
	if !stillChild(root, name, info) {
		return nil, errors.New("技能目录在扫描中变化，请重新选择")
	}
	name2, err := packageName(&tree)
	if err != nil {
		return nil, errors.New("同名目录的技能身份无法核实，不覆盖；请检查其 SKILL.md")
	}
	if name2 != name {
		return nil, errors.New("同名目录的技能身份无法核实，不覆盖；请检查其 SKILL.md")
	}
	return &tree, nil
}

// prepare records a bounded plan for one source directory and returns the
// confirmation the page shows. The caller holds s.mu and an open home.
func (s *Store) prepare(home *os.File, source sourceLocation, target Tool, now int64) (Preview, error) {
	if runtime.GOOS != "darwin" {
		return Preview{}, errors.New("本平台技能包安装尚未验证")
	}
	for id, plan := range s.plans {
		if plan.expiresMS < now {
			delete(s.plans, id)
		}
	}
	if len(s.plans)+len(s.trashPlans) >= maxPendingPlans {
		return Preview{}, errors.New("待处理预览过多，请取消旧预览后再选目录")
	}
	tree, err := s.sourceTree(home, source)
	if err != nil {
		return Preview{}, err
	}
	name, err := packageName(&tree)
	if err != nil {
		return Preview{}, err
	}
	if !target.permits(name) {
		return Preview{}, errors.New("目标工具保留此名称，未安装；请使用其他技能名称")
	}
	before, err := s.existing(home, target, name)
	if err != nil {
		return Preview{}, err
	}
	if before != nil && before.Revision == tree.Revision {
		return Preview{}, errors.New("这个技能包与已安装文件一致，无需更新")
	}
	old := map[string]node{}
	if before != nil {
		old = before.Nodes
	}
	changes := differences(old, tree.Nodes)
	count := len(changes)
	if len(changes) > 100 {
		changes = changes[:100]
	} else {
		changes = append([]Change(nil), changes...)
	}
	if now > int64(^uint64(0)>>1)-PlanTTL {
		return Preview{}, errors.New("时间不在支持范围")
	}
	expires := now + PlanTTL
	id, err := newUUID()
	if err != nil {
		return Preview{}, err
	}
	action := "install"
	var beforeRevision *string
	if before != nil {
		action = "update"
		beforeRevision = &before.Revision
	}
	plan := &plan{target: target, source: source, revision: tree.Revision, before: beforeRevision, name: name, expiresMS: expires}
	s.plans[id] = plan
	preview := Preview{
		PlanID: id, Name: name, Action: action, Files: tree.Files, Bytes: tree.Bytes,
		Changes: changes, ChangeCount: count, ExpiresMS: expires,
		Notice: fmt.Sprintf("目标：%s 用户级 Skills。确认后发布完整目录，更新保留旧包；客户端加载需单独核对。", target.label()),
		Target: &target,
	}
	return preview, nil
}

// Apply publishes the staged package exactly once and keeps the old version in
// the recovery record.
func (s *Store) Apply(id string, now int64) (Applied, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if runtime.GOOS != "darwin" {
		return Applied{}, errors.New("本平台技能包安装尚未验证")
	}
	plan := s.plans[id]
	if plan == nil {
		return Applied{}, errors.New("预览已失效，请重新预览")
	}
	if now > plan.expiresMS || now < plan.expiresMS-PlanTTL {
		return Applied{}, errors.New("预览已到期或时钟变化，请重新预览")
	}
	home, err := openDirectory(s.home)
	if err != nil {
		return Applied{}, errors.New("目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	tree, err := s.sourceTree(home, plan.source)
	if err != nil {
		return Applied{}, err
	}
	if tree.Revision != plan.revision {
		return Applied{}, errors.New("来源技能已变化，请重新预览；未安装")
	}
	name, err := packageName(&tree)
	if err != nil {
		return Applied{}, err
	}
	if name != plan.name {
		return Applied{}, errors.New("来源技能已变化，请重新预览；未安装")
	}
	current, err := s.existing(home, plan.target, plan.name)
	if err != nil {
		return Applied{}, err
	}
	var currentRevision *string
	if current != nil {
		currentRevision = &current.Revision
	}
	if !equalOptional(currentRevision, plan.before) {
		return Applied{}, errors.New("目标目录已变化，请重新预览；未安装")
	}
	records, err := recordsRootCreate(home)
	if err != nil {
		return Applied{}, errors.New("安装记录目录不可用")
	}
	defer records.Close()
	names, err := listNames(records, MaxNodes)
	if err != nil {
		return Applied{}, err
	}
	if len(names) >= MaxRecords {
		return Applied{}, errors.New("恢复记录达到 100 项，安装暂停；请核对并将不再需要的记录移入废纸篓")
	}
	skills, err := skillsRootCreate(home, plan.target)
	if err != nil {
		return Applied{}, errors.New("目标技能目录不可用")
	}
	defer skills.Close()
	transactionID, err := newUUID()
	if err != nil {
		return Applied{}, err
	}
	record, err := createDirExclusive(records, transactionID)
	if err != nil {
		return Applied{}, errors.New("安装记录目录无法独占创建，未覆盖现有文件")
	}
	defer record.Close()
	stage, err := createDirExclusive(record, "package")
	if err != nil {
		return Applied{}, errors.New("技能暂存目录无法独占创建，未覆盖现有文件")
	}
	defer stage.Close()
	if err := stageTree(stage, tree); err != nil {
		return Applied{}, err
	}
	receipt := Receipt{Schema: 1, ID: transactionID, Name: plan.name, CreatedMS: now, Before: plan.before, After: tree.Revision, Target: plan.target}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		return Applied{}, errors.New("安装记录无法序列化")
	}
	if err := writeNew(record, "receipt.json", encoded, false); err != nil {
		return Applied{}, err
	}
	observedBefore, err := fingerprintChild(skills, plan.name)
	if err != nil {
		return Applied{}, err
	}
	if !equalOptional(observedBefore, plan.before) {
		return Applied{}, errors.New("目标在暂存期间变化，未发布；恢复记录保留")
	}
	if !verifyApplyChains(s.home, plan.target, skills, records) {
		return Applied{}, errors.New("目标或记录目录链在暂存期间变化，未发布；暂存保留，请重新核对")
	}
	if err := publishDirectory(record, "package", skills, plan.name, plan.before != nil); err != nil {
		return Applied{}, err
	}
	delete(s.plans, id)
	if !verifyApplyChains(s.home, plan.target, skills, records) {
		return Applied{}, errors.New("技能包已发布，但当前目标或记录目录链已变化；请核对原件，不自动回移")
	}
	observed, err := fingerprintChild(skills, plan.name)
	if err != nil {
		return Applied{}, errors.New("技能目录已发布，但目标读回失败；请核对安装记录，保留目录未删除")
	}
	kept, err := fingerprintChild(record, "package")
	if err != nil {
		return Applied{}, errors.New("技能目录已发布，但保留目录读回失败；请核对安装记录")
	}
	if !equalOptional(observed, &tree.Revision) || !equalOptional(kept, plan.before) {
		return Applied{}, errors.New("目录已发布，但读回发现变化；旧包保留，请核对恢复记录")
	}
	verb := "安装"
	if plan.source.kind == sourceFromTool {
		verb = "同步"
	}
	if plan.source.kind == sourceFromEdited {
		verb = "保存"
	}
	return Applied{ID: transactionID, Name: plan.name, Notice: fmt.Sprintf("技能包已%s至 %s 用户级；可从记录恢复。请在目标客户端核对加载。", verb, plan.target.label())}, nil
}

// Cancel drops a pending plan without touching any file.
func (s *Store) Cancel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.plans, id)
	delete(s.trashPlans, id)
}

func fingerprintChild(parent *os.File, name string) (*string, error) {
	tree, err := scanChild(parent, name)
	if err != nil {
		return nil, err
	}
	if tree == nil {
		return nil, nil
	}
	return &tree.Revision, nil
}

func verifyApplyChains(homePath string, tool Tool, skills, records *os.File) bool {
	home, err := openDirectory(homePath)
	if err != nil {
		return false
	}
	defer home.Close()
	currentSkills, err := skillsRoot(home, tool)
	if err != nil {
		return false
	}
	defer currentSkills.Close()
	currentRecords, err := recordsRoot(home)
	if err != nil {
		return false
	}
	defer currentRecords.Close()
	return sameDirectory(skills, currentSkills) && sameDirectory(records, currentRecords)
}

func recordsRootCreate(home *os.File) (*os.File, error) {
	if err := ensureChildDir(home, ".agents"); err != nil {
		return nil, err
	}
	agents, err := openChild(home, ".agents", true)
	if err != nil {
		return nil, err
	}
	defer agents.Close()
	if err := ensureChildDir(agents, ".agentisland-skill-installs"); err != nil {
		return nil, err
	}
	return openChild(agents, ".agentisland-skill-installs", true)
}

func skillsRootCreate(home *os.File, tool Tool) (*os.File, error) {
	if err := ensureChildDir(home, tool.directory()); err != nil {
		return nil, err
	}
	base, err := openChild(home, tool.directory(), true)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if err := ensureChildDir(base, "skills"); err != nil {
		return nil, err
	}
	return openChild(base, "skills", true)
}

// PreviewDirectory plans an install from a folder the user picked.
func (s *Store) PreviewDirectory(path string, target Tool, now int64) (Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := openDirectory(s.home)
	if err != nil {
		return Preview{}, errors.New("目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	return s.prepare(home, sourceLocation{kind: sourceFromDirectory, path: path}, target, now)
}

// SyncPreview plans copying one inventoried skill into another tool, after
// rechecking that the listed directory and SKILL.md are still the same files.
func (s *Store) SyncPreview(id, generation string, target Tool, now int64) (Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.generation {
		return Preview{}, errors.New("技能清单已更新，请刷新后重新选择来源")
	}
	source, ok := s.sources[id]
	if !ok {
		return Preview{}, errors.New("来源技能不可核实，请刷新清单")
	}
	if source.tool == target {
		return Preview{}, errors.New("来源与目标工具相同，无需同步")
	}
	home, err := openDirectory(s.home)
	if err != nil {
		return Preview{}, errors.New("目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	root, err := skillsRoot(home, source.tool)
	if errors.Is(err, os.ErrNotExist) {
		return Preview{}, errors.New("来源目录已变化，请刷新")
	}
	if err != nil {
		return Preview{}, err
	}
	defer root.Close()
	directory, err := openChild(root, source.name, true)
	if err != nil {
		return Preview{}, errors.New("来源目录已变化，请刷新")
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || source.directory == nil || !os.SameFile(info, source.directory) {
		return Preview{}, errors.New("来源技能元数据已变化，请刷新清单")
	}
	skill, err := openChild(directory, "SKILL.md", false)
	if err != nil {
		return Preview{}, errors.New("来源技能元数据已变化，请刷新清单")
	}
	defer skill.Close()
	skillInfo, err := skill.Stat()
	if err != nil || source.skill == nil || !sameStamp(source.skill, skillInfo) {
		return Preview{}, errors.New("来源技能元数据已变化，请刷新清单")
	}
	preview, err := s.prepare(home, sourceLocation{kind: sourceFromTool, tool: source.tool, name: source.name, directory: source.directory}, target, now)
	if err != nil {
		return Preview{}, err
	}
	preview.Source = &source.tool
	preview.Notice = fmt.Sprintf("%s → %s 用户级。复制完整包，更新保留旧包；工具专属字段和正文语法不转换，需在目标工具核对加载。", source.tool.label(), target.label())
	return preview, nil
}

// sameStamp reproduces the Rust file stamp: identity, size, mtime and mode
// must all still match what the inventory recorded.
func sameStamp(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() &&
		before.ModTime().Equal(after.ModTime()) && before.Mode() == after.Mode()
}
