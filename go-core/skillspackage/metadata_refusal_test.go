package skillspackage

import (
	"strings"
	"testing"
)

// packageName 有多处生产调用，但它的拒绝路径此前一次都没被触发：既有用例都喂合法
// 元数据。这里的每一条都是用户很容易写出的形状，报错文案会直接显示给他看。
func TestPackageNameRefusesMalformedMetadata(t *testing.T) {
	tree := func(skill string) *Tree {
		return &Tree{Nodes: map[string]node{"SKILL.md": {bytes: []byte(skill), present: true}}}
	}
	for _, tc := range []struct {
		name   string
		skill  string
		errHas string
	}{
		{
			// 括号没闭合：解码器失败，且必须报「YAML 不合法」——放它过去会落到
			// 「名称需要字符串」那条，读者看到的失败原因就错了。
			name:   "invalid yaml",
			skill:  "---\nname: [unclosed\ndescription: x\n---\nBody.\n",
			errHas: "技能元数据 YAML 不合法",
		},
		{
			// 元数据区里像配置块却截断（缩进后的键没有父级）：解码器失败而不是静默当成正文。
			name:   "truncated block",
			skill:  "---\nname: ok\ndescription: Fine.\n  nested: [unclosed\n---\nBody.\n",
			errHas: "技能元数据 YAML 不合法",
		},
		{
			// name 是列表而不是字符串。
			name:   "name is not a string",
			skill:  "---\nname: [a, b]\ndescription: Fine.\n---\nBody.\n",
			errHas: "技能名称需要字符串",
		},
		{
			name:   "description is not a string",
			skill:  "---\nname: ok\ndescription: {a: b}\n---\nBody.\n",
			errHas: "技能说明需要字符串",
		},
		{
			name:   "blank description",
			skill:  "---\nname: ok\ndescription: \"   \"\n---\nBody.\n",
			errHas: "技能说明不能为空",
		},
		{
			name:   "invalid skill name",
			skill:  "---\nname: Not A Skill\ndescription: Fine.\n---\nBody.\n",
			errHas: "技能名称需为 1–64 位小写字母、数字及单连字符",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := packageName(tree(tc.skill))
			if err == nil {
				t.Fatalf("%s must be refused", tc.name)
			}
			if !strings.Contains(err.Error(), tc.errHas) {
				t.Errorf("%s message = %q, want it to contain %q", tc.name, err.Error(), tc.errHas)
			}
		})
	}
}

// 合法输入必须仍然通过，否则上面那组断言可以靠「一律拒绝」被满足。
func TestPackageNameAcceptsAValidFrontmatter(t *testing.T) {
	tree := &Tree{Nodes: map[string]node{"SKILL.md": {
		bytes:   []byte("\ufeff---\nname: valid-skill\ndescription: Test a bounded local installation.\n---\nBody.\n"),
		present: true,
	}}}
	name, err := packageName(tree)
	if err != nil || name != "valid-skill" {
		t.Fatalf("valid frontmatter: %q %v", name, err)
	}
}
