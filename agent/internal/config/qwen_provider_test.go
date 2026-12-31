package config

import "testing"

func TestQwenRequiresExplicitProviderAndCompleteConfiguration(t *testing.T) {
	values := map[string]string{"TRANSLATION_PROVIDER": "qwen", "DASHSCOPE_API_KEY": "test-key", "QWEN_API_HOST": "workspace.cn-beijing.maas.aliyuncs.com"}
	c, err := Load(func(k string) string { return values[k] })
	if err != nil || c.TranslationProvider != "qwen" {
		t.Fatal("explicit Qwen configuration rejected")
	}
	if c.QwenKeepConnections {
		t.Error("connections are kept without being asked to")
	}
	for value, want := range map[string]bool{"false": false, "true": true} {
		values["QWEN_KEEP_CONNECTIONS"] = value
		if c, err := Load(func(k string) string { return values[k] }); err != nil || c.QwenKeepConnections != want {
			t.Errorf("QWEN_KEEP_CONNECTIONS=%s: %v %v", value, c.QwenKeepConnections, err)
		}
	}
	values["QWEN_KEEP_CONNECTIONS"] = "yes"
	if _, err := Load(func(k string) string { return values[k] }); err == nil {
		t.Error("an unclear QWEN_KEEP_CONNECTIONS was accepted")
	}
	delete(values, "QWEN_KEEP_CONNECTIONS")
	for _, host := range []string{"", "host/path", "user:secret@host", "host?key=value"} {
		values["QWEN_API_HOST"] = host
		if _, err := Load(func(k string) string { return values[k] }); err == nil {
			t.Fatal("unsafe Qwen endpoint accepted")
		}
	}
}
