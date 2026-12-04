package skillspackage

import (
	"errors"
	"fmt"
	"os"
)

type Applied struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Notice string `json:"notice"`
}

// Restore checks the revision again and moves whole directory trees. The
// receipt survives unchanged and describes both sides of the move.
func (s *Store) Restore(id, expected string) (Applied, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := openDirectory(s.home)
	if err != nil {
		return Applied{}, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	records, err := recordsRoot(home)
	if err != nil {
		return Applied{}, errors.New("安装记录目录不可读")
	}
	defer records.Close()
	inspected, err := inspectRecovery(home, records, id)
	if err != nil {
		return Applied{}, err
	}
	if inspected.row.State != "applied" || inspected.row.Revision != expected {
		return Applied{}, errors.New("恢复对象已变化，请刷新；未覆盖文件")
	}
	receipt := inspected.receipt
	record, err := openChild(records, id, true)
	if err != nil {
		return Applied{}, errors.New("安装记录目录不可读")
	}
	defer record.Close()
	skills, err := skillsRoot(home, receipt.Target)
	if err != nil {
		return Applied{}, errors.New("恢复目标目录已变化")
	}
	defer skills.Close()
	chain := restoreDirectories{homePath: s.home, home: home, records: records, record: record, skills: skills}
	if !chain.matches(receipt) {
		return Applied{}, errors.New("恢复目标或记录目录链已变化，未恢复；请重新核对")
	}
	live, err := scanChild(skills, receipt.Name)
	if err != nil {
		return Applied{}, err
	}
	checked, err := inspectKeptPackage(record, receipt, live)
	if err != nil {
		return Applied{}, err
	}
	if checked.row.State != "applied" || checked.row.Revision != expected || !treeStillAt(skills, receipt.Name, checked.live) || !treeStillAt(record, "package", checked.kept) {
		return Applied{}, errors.New("恢复对象在核对期间变化，未恢复")
	}
	if !chain.matches(receipt) {
		return Applied{}, errors.New("恢复目标或记录目录链已变化，未恢复；请重新核对")
	}
	if receipt.Before == nil {
		err = publishDirectory(skills, receipt.Name, record, "package", false)
	} else {
		err = publishDirectory(record, "package", skills, receipt.Name, true)
	}
	if err != nil {
		return Applied{}, err
	}

	if !chain.matches(receipt) {
		return Applied{}, errors.New("已执行技能恢复，但当前目标或记录目录链已变化；请核对原件，不自动回移")
	}
	after, err := inspectRecovery(home, records, id)
	if err != nil {
		return Applied{}, errors.New("已执行技能恢复，但读回不可用；请核对目录及安装记录")
	}
	if !chain.matches(receipt) || !sameReceipt(receipt, after.receipt) || after.row.State != "inactive" ||
		!sameTreeDirectory(checked.live, after.kept) || !sameTreeDirectory(checked.kept, after.live) {
		return Applied{}, errors.New("已执行恢复，但读回发现变化，请核对保留目录")
	}
	return Applied{ID: id, Name: receipt.Name, Notice: fmt.Sprintf("%s 技能目录已恢复，本次包仍保留。启停配置未改动，请在客户端核对加载。", receipt.Target.label())}, nil
}

type restoreDirectories struct {
	homePath                      string
	home, records, record, skills *os.File
}

func (d restoreDirectories) matches(receipt Receipt) bool {
	currentHome, err := openDirectory(d.homePath)
	if err != nil {
		return false
	}
	defer currentHome.Close()
	currentRecords, err := recordsRoot(currentHome)
	if err != nil {
		return false
	}
	defer currentRecords.Close()
	currentRecord, err := openChild(currentRecords, receipt.ID, true)
	if err != nil {
		return false
	}
	defer currentRecord.Close()
	currentSkills, err := skillsRoot(currentHome, receipt.Target)
	if err != nil {
		return false
	}
	defer currentSkills.Close()
	return sameDirectory(d.home, currentHome) && sameDirectory(d.records, currentRecords) &&
		sameDirectory(d.record, currentRecord) && sameDirectory(d.skills, currentSkills)
}

func sameDirectory(before, after *os.File) bool {
	first, err := before.Stat()
	if err != nil {
		return false
	}
	second, err := after.Stat()
	return err == nil && os.SameFile(first, second)
}

func treeStillAt(parent *os.File, name string, tree *Tree) bool {
	if tree != nil {
		return stillChild(parent, name, tree.rootInfo)
	}
	file, err := openChild(parent, name, true)
	if err == nil {
		file.Close()
	}
	return errors.Is(err, os.ErrNotExist)
}

func sameTreeDirectory(before, after *Tree) bool {
	if before == nil || after == nil {
		return before == nil && after == nil
	}
	return before.Revision == after.Revision && os.SameFile(before.rootInfo, after.rootInfo)
}
