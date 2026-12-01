package secrets

import "testing"

func TestFind(t *testing.T) {
	bad := []string{
		"-----BEGIN RSA PRIVATE KEY-----\nabc",
		"key AKIAIOSFODNN7EXAMPLE",
		"token ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"password: hunter2hunter2",
		"пароль = qwerty123",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz012345",
	}
	for _, s := range bad {
		if Find(s) == "" {
			t.Errorf("not detected: %q", s)
		}
	}
	good := []string{"Решили хранить пароли в Key Vault", "we use sk for short", "password policy notes"}
	for _, s := range good {
		if n := Find(s); n != "" {
			t.Errorf("false positive %q: %s", s, n)
		}
	}
}
