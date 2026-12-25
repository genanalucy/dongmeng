package config

import "testing"

func TestAppStoreProductsEnv(t *testing.T) {
	products, err := appStoreProductsEnv(" com.livetrans.pro.monthly=pro, com.livetrans.max.yearly = max ,")
	if err != nil || len(products) != 2 || products["com.livetrans.pro.monthly"] != "pro" || products["com.livetrans.max.yearly"] != "max" {
		t.Fatalf("products = %v, %v", products, err)
	}
	if products, err := appStoreProductsEnv(""); err != nil || len(products) != 0 {
		t.Fatalf("empty = %v, %v", products, err)
	}
	for _, bad := range []string{"com.x", "com.x=gold", "=pro", "com.x=pro,com.y"} {
		if _, err := appStoreProductsEnv(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
