package view

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/rainforest/internal/gui"
	"github.com/thedavidweng/rainforest/locales"
)

type folderForm struct {
	ruleID   string
	paused   bool
	path     string
	videos   bool
	keep     bool
	schedule string
	minutes  float64
	conflict string
	nodeID   string
	err      string
	saving   bool
}

func (a *App) openFolderForm(rule *gui.BackupRuleDTO, path string) {
	f := folderForm{
		path:     path,
		videos:   true,
		keep:     true,
		schedule: scheduleImmediate,
		minutes:  defaultIntervalMinutes,
		conflict: "skip",
	}
	if a.settings != nil && a.settings.DefaultConflictPolicy != "" {
		f.conflict = a.settings.DefaultConflictPolicy
	}
	if rule != nil {
		f.ruleID, f.paused = rule.ID, rule.Paused
		f.videos, f.schedule = rule.IncludeVideos, rule.ScheduleMode
		if rule.ConflictPolicy != "" {
			f.conflict = rule.ConflictPolicy
		}
		if rule.IntervalMinutes > 0 {
			f.minutes = float64(rule.IntervalMinutes)
		}
		if rule.DestinationNodeID != "" {
			f.nodeID = rule.DestinationNodeID
			a.probeFor(f.nodeID)
		}
	}
	a.backup.form = f
	a.backup.open = true
}

func (a *App) saveFolder(m locales.Messages) {
	f := &a.backup.form
	path := strings.TrimSpace(f.path)
	switch {
	case path == "":
		f.err = m.BackupErrorFolder()
		return
	case f.schedule == scheduleInterval && (f.minutes < minIntervalMinutes || f.minutes > maxIntervalMinutes):
		f.err = m.BackupErrorInterval()
		return
	}
	keep := f.keep
	in := gui.BackupRuleInput{
		KeepFolderStructure: &keep,
		LocalPath:           path,
		IncludeVideos:       f.videos,
		ScheduleMode:        f.schedule,
		IntervalMinutes:     int(f.minutes),
		ConflictPolicy:      f.conflict,
		DestinationNodeID:   strings.TrimSpace(f.nodeID),
		Paused:              f.paused,
	}
	id := f.ruleID
	f.err, f.saving = "", true
	a.do(func(ctx context.Context) func() {
		var rule *gui.BackupRuleDTO
		var err error
		if id == "" {
			rule, err = a.svc.Backups.Add(ctx, in)
		} else {
			rule, err = a.svc.Backups.Update(ctx, id, in)
		}
		return func() {
			a.backup.form.saving = false
			if err != nil {
				a.backup.form.err = errMessage(err)
				return
			}
			a.upsertRule(*rule)
			a.backup.open = false
		}
	})
}

func (a *App) folderDialog(c *ui.Context, m locales.Messages) {
	b := &a.backup
	ui.DialogBase(c, &b.open, func(backdrop, panel ui.Element) {
		dialogFrame(c, backdrop, panel, 520)
		if a.hostedPicker(c) {
			return
		}
		ui.Column(c).Children(func() {
			title := m.BackupAddFolder()
			if b.form.ruleID != "" {
				title = m.BackupEditFolder()
			}
			ui.Text(c, title).FontSize(20).FontWeight(700).Padding(24, 28, 4)
			ui.Column(c).Gap(16).Padding(12, 28, 20).Children(func() {
				a.folderFields(c, m)
			})
			a.folderFooter(c, m)
		})
	})
}

func (a *App) folderFields(c *ui.Context, m locales.Messages) {
	t := c.Theme()
	f := &a.backup.form
	ui.Form(c, func() {
		ui.Field(c, m.BackupFolder(), func() {
			ui.Row(c).Gap(8).Children(func() {
				outlined(c, ui.TextInput(c, &f.path)).ReadOnly(true).Grow(1).MinWidth(0)
				if secondaryButton(c, nil, m.CommonChoose(), false).Clicked() {
					a.pickBackupFolder(func(path string) { f.path, f.err = path, "" })
				}
			})
		})
		ui.Field(c, m.ReviewUploadTo(), func() {
			a.destinationRow(c, m, a.destinationPath(m, f.nodeID, ""), func() {
				a.openPicker(f.nodeID, func(id string) { f.nodeID = id })
			}, nil)
		})
		ui.Field(c, m.OptionIncludeVideos(), func() { ui.Switch(c, &f.videos) })
		ui.Field(c, m.OptionKeepStructure(), func() {
			a.structureSwitch(c, m, &f.keep, a.folderStructureSupported(f.nodeID))
		})
		ui.Field(c, m.BackupBackUp(), func() {
			codeSelect(c.Key("schedule"), &f.schedule, scheduleCodes, func(code string) string {
				if code == scheduleInterval {
					return m.BackupScheduleInterval()
				}
				return m.BackupScheduleImmediate()
			})
		})
		if f.schedule == scheduleInterval {
			ui.Field(c, m.BackupEvery(), func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.NumberInput(c, &f.minutes, minIntervalMinutes, maxIntervalMinutes, 5).Width(150).Shrink(0).FontFeatures("tnum")
					ui.Text(c, m.BackupMinutes()).TextColor(t.TextMuted).Margin(0, 0, 0, 4)
				})
			})
		}
		ui.Field(c, m.OptionIfExists(), func() {
			codes := []string{"skip", "rename"}
			if f.conflict == "fail" {
				codes = append(codes, "fail")
			}
			codeSelect(c.Key("conflict"), &f.conflict, codes, func(code string) string { return conflictLabel(m, code, false) })
		})
	})
}

func (a *App) folderFooter(c *ui.Context, m locales.Messages) {
	t := c.Theme()
	b := &a.backup
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(8, 28, 24).Children(func() {
		ui.Text(c, b.form.err).TextColor(t.Danger).FontSize(12).Grow(1)
		if secondaryButton(c, nil, m.CommonCancel(), false).Clicked() {
			b.open = false
		}
		confirm := m.BackupAddFolder()
		if b.form.ruleID != "" {
			confirm = m.BackupSaveChanges()
		}
		if primaryButton(c, nil, confirm, b.form.saving).Clicked() {
			a.saveFolder(m)
		}
	})
}

func (a *App) folderStructureSupported(nodeID string) bool {
	if nodeID == "" {
		return true
	}
	st := a.probeFor(nodeID)
	return st.state != loadDone || st.value.StructureSupported
}
