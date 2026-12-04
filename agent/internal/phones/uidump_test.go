package phones

import "testing"

func TestParseUIDump(t *testing.T) {
	out := "UI hierchary dumped to: x\n<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><hierarchy rotation=\"0\">" +
		`<node index="0" text="" resource-id="" class="android.widget.FrameLayout" package="com.example" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[0,0][1080,2400]">` +
		`<node index="0" text="登录" resource-id="com.example:id/login" class="android.widget.Button" package="com.example" content-desc="" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[100,1800][980,1950]" />` +
		`<node index="1" text="" resource-id="com.example:id/pwd" class="android.widget.EditText" package="com.example" content-desc="密码" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="true" scrollable="false" long-clickable="true" password="true" selected="false" bounds="[100,1500][980,1650]" />` +
		`<node index="2" text="" resource-id="" class="android.view.View" package="com.example" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[0,0][10,10]" />` +
		`</node></hierarchy>`
	scr, err := parseUIDump(out)
	if err != nil {
		t.Fatal(err)
	}
	if scr.Package != "com.example" || scr.Width != 1080 || scr.Height != 2400 {
		t.Fatalf("screen %+v", scr)
	}
	if len(scr.Elements) != 2 {
		t.Fatalf("want 2 useful elements, got %d: %+v", len(scr.Elements), scr.Elements)
	}
	b := scr.Elements[0]
	if b.Text != "登录" || b.ResID != "login" || b.Class != "Button" || !b.Clickable {
		t.Fatalf("button %+v", b)
	}
	if x, y := b.Center(); x != 540 || y != 1875 {
		t.Fatalf("center %d,%d", x, y)
	}
	e := scr.Elements[1]
	if !e.Editable || !e.Password || !e.Focused || e.Desc != "密码" {
		t.Fatalf("edit %+v", e)
	}
	if _, err := parseUIDump("ERROR: could not get idle state."); err == nil {
		t.Fatal("want error on no xml")
	}
}
