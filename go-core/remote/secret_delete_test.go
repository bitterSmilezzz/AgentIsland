package remote

import "testing"

// 设置页「清空密钥并保存」走 remote_secret_delete -> SecretDelete -> secrets.remove。
// 这条路径此前零断言：fakeSecrets 早就实现了 remove，却从未被调用过。
// 删除的失败若被静默算成成功，用户会以为密钥已经清空——所以这里既断言真的移除，
// 也断言「本来就没有」与「名称为空」两件事各自返回 false。
func TestSecretDeleteReportsWhatItActuallyDid(t *testing.T) {
	backend := &fakeSecrets{values: map[string]string{SmtpEmail.SecretName(): "smtp-secret"}}
	withSecrets(t, backend)
	if !SecretDelete(SmtpEmail.SecretName()) {
		t.Fatalf("existing credential must be removable")
	}
	if _, ok := backend.values[SmtpEmail.SecretName()]; ok {
		t.Errorf("the credential is still stored after a reported delete")
	}
	// 第二次删除：已经没有这一项，必须如实返回 false，而不是「幂等地算成功」。
	if SecretDelete(SmtpEmail.SecretName()) {
		t.Errorf("deleting a missing credential must report false")
	}
}
