package view

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/rainforest/internal/gui"
	"github.com/thedavidweng/rainforest/locales"
)

const (
	recentTransfers = 4
	maxThumbs       = 24
	thumbCacheCap   = 128
	thumbColumns    = 8
	reviewWidth     = 640
	dropZoneHeight  = 280
)

var conflictPolicies = []string{"skip", "rename", "fail"}

type pageState struct {
	review   reviewState
	activity activityState
}

func (a *App) pickFiles() {
	a.do(func(ctx context.Context) func() {
		paths, err := a.svc.Transfers.PickFiles(ctx)
		return func() { a.picked(paths, err) }
	})
}

func (a *App) pickDirectory() {
	a.do(func(ctx context.Context) func() {
		path, err := a.svc.Transfers.PickDirectory(ctx)
		var paths []string
		if path != "" {
			paths = []string{path}
		}
		return func() { a.picked(paths, err) }
	})
}

func (a *App) picked(paths []string, err error) {
	if err != nil {
		a.toastError(err)
		return
	}
	a.openUploadReview(paths)
}

func (a *App) uploadPage(c *ui.Context, r *ui.Route) {
	m := tr(c)
	r.Title(m.UploadTitle())
	pageFrame(c, m.UploadTitle(), m.UploadSubtitle(), nil, func() {
		a.dropZone(c, m)
		a.recentUploads(c, m)
		a.recentActivity(c, m)
		ui.Text(c, m.UploadSupported()).FontSize(12).TextColor(c.Theme().TextMuted)
	})
	a.reviewDialog(c, m)
}

func (a *App) dropZone(c *ui.Context, m locales.Messages) {
	t := c.Theme()
	zone := ui.Column(c).MinHeight(dropZoneHeight).Padding(32).Gap(8).Center().Radius(radiusCard)
	if paths := zone.DroppedFiles(); len(paths) > 0 {
		a.openUploadReview(paths)
	}
	over := zone.FileDragOver()
	if over {
		zone.Background(t.Surface).Border(2, t.Accent)
	} else {
		zone.Background(t.Background).Border(1.5, t.Border).BorderStyle(ui.BorderDashed)
	}
	zone.Children(func() {
		ui.Box(c).Size(72, 72).Radius(36).Background(t.Surface).Center().Margin(0, 0, 8).Children(func() {
			ui.Icon(c, iconCloudArrowUp).FontSize(36).TextColor(t.Text)
		})
		ui.Text(c, m.UploadDropTitle()).FontSize(20).FontWeight(600).TextAlign(ui.Center)
		ui.Text(c, m.UploadDropBody()).TextColor(t.TextMuted).TextAlign(ui.Center).MaxWidth(420)
		ui.Row(c).Gap(10).Margin(12, 0, 0).Children(func() {
			if primaryButton(c, iconPlus, m.UploadChooseFiles(), a.preview).Clicked() {
				a.pickFiles()
			}
			if secondaryButton(c, iconFolder, m.UploadChooseFolder(), a.preview).Clicked() {
				a.pickDirectory()
			}
		})
	})
}

func recentActivityItems(active, history []gui.TransferDTO) (recent [recentTransfers]gui.TransferDTO, count int) {
	count = copy(recent[:], active)
	count += copy(recent[count:], history)
	return recent, count
}

func (a *App) recentActivity(c *ui.Context, m locales.Messages) {
	t := c.Theme()
	recent, count := recentActivityItems(a.active, a.history)
	ui.Column(c).Gap(10).Children(func() {
		sectionTitle(c, m.UploadRecent(), func() {
			link := ui.ButtonBase(c).Label(m.CommonViewAll()).Padding(4, 12).Radius(radiusPill).Cursor(ui.CursorPointer)
			if link.Hovered() {
				link.Background(t.SurfaceHover)
			}
			link.Children(func() { ui.Text(c, m.CommonViewAll()).FontWeight(500) })
			if link.Clicked() {
				a.router.Push("/activity")
			}
		})
		if count == 0 {
			ui.Text(c, m.UploadNothingYet()).TextColor(t.TextMuted)
			return
		}
		card(c, func() {
			ui.Column(c).Gap(1).Dividers(1, t.Border).Children(func() {
				for i := 0; i < count; i++ {
					a.transferRow(c.Key(recent[i].ID), recent[i], true)
				}
			})
		}).Padding(0)
	})
}
