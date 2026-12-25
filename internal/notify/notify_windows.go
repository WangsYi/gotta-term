//go:build windows

package notify

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func sendPlatform(ev Event) {
	title := psXMLSafe(ev.Title)
	body := psXMLSafe(ev.Body)
	toastAttrs := ""
	if ev.Urgency >= UrgencyCritical {
		toastAttrs = ` scenario="reminder"`
	}
	audioTag := `<audio silent="true"/>`
	if ev.Sound {
		if ev.Urgency >= UrgencyCritical {
			audioTag = `<audio src="ms-winsoundevent:Notification.Reminder"/>`
		} else {
			audioTag = `<audio src="ms-winsoundevent:Notification.Default"/>`
		}
	}
	script := fmt.Sprintf(
		`[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null; `+
			`[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null; `+
			`$x = New-Object Windows.Data.Xml.Dom.XmlDocument; `+
			`$x.LoadXml('<toast%s><visual><binding template="ToastGeneric"><text>%s</text><text>%s</text></binding></visual>%s</toast>'); `+
			`$t = New-Object Windows.UI.Notifications.ToastNotification $x; `+
			`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Gotta').Show($t)`,
		toastAttrs, title, body, audioTag,
	)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		_ = cmd.Run()
	}()
}

func psXMLSafe(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
		"\r", " ",
		"\n", " ",
	)
	return r.Replace(s)
}
