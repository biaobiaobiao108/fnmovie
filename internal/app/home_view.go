package app

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	homeHeroFadeDuration     = 180 * time.Millisecond
	homeArtworkAspect        = 16.0 / 9
	homeContinueMinWidth     = 208
	homeContinueMaxWidth     = 272
	homeContinueCardGap      = 16
	homeSectionsGap          = 16
	homeContinueHeaderHeight = 36
	homeContinueGap          = 8
	homeContinueCaption      = 52
)

var homeDetailIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7v.1"/></svg>`))

var homeNextIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 6l6 6-6 6"/></svg>`))

// Keep both home sections in the available viewport; only the record row scrolls.
func homeViewportLayout(width, height float32) (heroHeight, cardWidth, rowHeight float32) {
	// Reserve a complete row of compact cards, then let the backdrop grow
	// toward its full widescreen height before enlarging the cards.
	artworkHeight := height - homeSectionsGap - homeContinueHeaderHeight - homeContinueGap - homeContinueCaption
	heroHeight = min(width/homeArtworkAspect, max(float32(120), artworkHeight-homeContinueMinWidth/homeArtworkAspect))
	preferredCardWidth := min(homeContinueMaxWidth, width/3-homeContinueCardGap)
	cardWidth = max(homeContinueMinWidth, min(preferredCardWidth, (artworkHeight-heroHeight)*homeArtworkAspect))
	rowHeight = cardWidth/homeArtworkAspect + homeContinueCaption
	return
}

func (a *appState) homeView(c *ui.Context) {
	if a.home.AllContinue {
		a.homeContinueGrid(c)
		return
	}
	width, height := c.Size()
	page := ui.Column(c.Key("home-viewport")).Bind(&a.home.ViewportHandle).Grow(1).FillHeight().FillWidth().Padding(movieTitleBarHeight+16, 0, 0, 0).Gap(homeSectionsGap)
	bounds := a.home.ViewportHandle.Bounds(c)
	if bounds.W > 0 && bounds.H > 0 {
		width, height = bounds.W, max(1, bounds.H-float32(movieTitleBarHeight+16))
	} else {
		width, height = max(1, width-float32(movieSidebarWidth+movieMainHorizontalInset*2)), max(1, height-float32(movieTitleBarHeight+100))
	}
	heroHeight, cardWidth, rowHeight := homeViewportLayout(width, height)
	recordCount := min(10, len(a.home.Continue))
	canScroll := float32(recordCount)*(cardWidth+homeContinueCardGap)-homeContinueCardGap > width
	page.Children(func() {
		a.homeCarouselSized(c, heroHeight)
		ui.Column(c).FillWidth().Gap(homeContinueGap).Children(func() {
			a.homeContinueHeader(c, canScroll, cardWidth)
			if recordCount > 0 {
				ui.ScrollHorizontal(c.Key("home-continue-row")).FillWidth().Height(rowHeight).TrackScroll(&a.home.RowScroll).Gap(homeContinueCardGap).Children(func() {
					for _, item := range a.home.Continue[:recordCount] {
						a.homeContinueCard(c, item, cardWidth)
					}
				})
			} else {
				a.homeContinueEmpty(c, rowHeight)
			}
		})
	})
}

func (a *appState) homeContinueHeader(c *ui.Context, canScroll bool, cardWidth float32) {
	ui.Row(c).Height(homeContinueHeaderHeight).FillWidth().AlignItems(ui.Center).Gap(homeContinueGap).Children(func() {
		ui.Text(c, "继续观看").FontSize(20).Bold().Grow(1)
		if a.home.ContinueDetailLoading {
			ui.Text(c, "正在读取详情…").FontSize(12).TextColor(c.Theme().TextMuted).SingleLine()
		} else if a.home.ContinueDetailErr != "" {
			ui.Text(c, "详情读取失败").FontSize(12).TextColor(c.Theme().TextMuted).SingleLine()
			if actionButton(c.Key("home-continue-detail-retry"), "重试详情").Clicked() {
				a.openContinueDetail(a.home.ContinueDetailRecord)
			}
		}
		if a.home.ContinueErr != "" && len(a.home.Continue) > 0 {
			if actionButton(c.Key("home-continue-retry"), "重试").Clicked() {
				a.loadContinueWatching(true)
			}
		}
		if len(a.home.Continue) > 0 {
			if actionButton(c.Key("home-continue-all"), "查看全部 ›").BorderWidth(0).Background(ui.Transparent).TextColor(c.Theme().Accent).Clicked() {
				a.navigateCatalog("home", "", true)
			}
		}
		if canScroll {
			scroll := &a.home.RowScroll
			step := cardWidth + homeContinueCardGap
			animation := ui.Animation{Duration: navigationMotionDuration}
			if c.Preferences().ReduceMotion {
				animation.Duration = 0
			}
			for _, control := range []struct {
				label    string
				icon     *ui.SVG
				target   float32
				disabled bool
			}{
				{"向左浏览继续观看", playerOverlayIcons["back"], max(0, scroll.X-step), scroll.X <= 0.5},
				{"向右浏览继续观看", homeNextIcon, min(scroll.MaxX, scroll.X+step), scroll.X >= scroll.MaxX-0.5},
			} {
				button := actionButton(c.Key(control.label), "").Size(32, 32).Padding(0).Label(control.label).Disabled(control.disabled)
				button.Children(func() { ui.Icon(c, control.icon).Size(16, 16) })
				if button.Clicked() {
					scroll.ScrollTo(control.target, 0, animation)
				}
			}
		}
	})
}

func (a *appState) homeContinueEmpty(c *ui.Context, height float32) {
	box := ui.Box(c.Key("home-continue-empty")).FillWidth().Center()
	if height > 0 {
		box = box.Height(height)
	} else {
		box = box.Grow(1).FillHeight()
	}
	box.Children(func() {
		ui.Column(c).Center().Gap(8).Children(func() {
			switch {
			case !a.loggedIn:
				ui.Text(c, "登录后可查看观看记录").FontSize(13).TextColor(c.Theme().TextMuted)
			case a.server == nil:
				ui.Text(c, "影视服务器暂不可用").FontSize(13).TextColor(c.Theme().TextMuted)
			case a.home.ContinueLoading || a.home.ContinueUpdatedAt.IsZero() && a.home.ContinueErr == "":
				ui.Spinner(c).FontSize(18)
				ui.Text(c, "正在读取观看记录…").FontSize(13).TextColor(c.Theme().TextMuted)
			case a.home.ContinueErr != "":
				ui.Text(c, "观看记录读取失败："+a.home.ContinueErr).FontSize(13).TextColor(c.Theme().TextMuted).MaxLines(2).TextAlign(ui.Center)
				if actionButton(c.Key("home-continue-retry-empty"), "重试").Clicked() {
					a.loadContinueWatching(true)
				}
			default:
				ui.Text(c, "暂无继续观看的内容").FontSize(13).TextColor(c.Theme().TextMuted)
			}
		})
	})
}

func (a *appState) homeCarouselSized(c *ui.Context, height float32) {
	width, _ := c.Size()
	hero := ui.Box(c.Key("home-carousel")).Bind(&a.home.HeroHandle).FillWidth().Radius(16).Clip().Background(ui.Hex("#13161b")).Border(1, c.Theme().Border).Label("首页推荐海报")
	contentWidth := a.home.HeroHandle.Bounds(c).W
	if contentWidth <= 0 {
		contentWidth = max(1, width-float32(movieSidebarWidth+movieMainHorizontalInset*2))
	}
	hero.Height(height)
	a.home.HeroHover = hero.Hovered()
	if len(a.home.Heroes) == 0 {
		hero.Center().Children(func() {
			ui.Column(c).Gap(14).Center().MaxWidth(440).Children(func() {
				if a.home.HeroLoading {
					ui.Spinner(c).FontSize(20).TextColor(ui.Hex("#ffffff"))
					ui.Text(c, "正在挑选你的影视库…").FontSize(15).TextColor(ui.Hex("#ffffff"))
				} else {
					label := "影视库中还没有可展示的影片"
					if a.home.HeroErr != "" {
						label = a.home.HeroErr
					}
					ui.Text(c, label).FontSize(15).TextColor(ui.Hex("#ffffff")).MaxLines(3).TextAlign(ui.Center)
					if actionButton(c.Key("home-hero-retry"), "重新加载").Clicked() {
						a.loadHomeHeroes(true)
					}
				}
			})
		})
		return
	}
	index := max(0, min(len(a.home.Heroes)-1, a.home.HeroIndex))
	item := a.home.Heroes[index]
	fade := float32(1)
	if !c.Preferences().ReduceMotion && !a.home.HeroChangedAt.IsZero() {
		fade = max(float32(0), min(float32(1), float32(c.Now().Sub(a.home.HeroChangedAt))/float32(homeHeroFadeDuration)))
	}
	hero.Children(func() {
		if fade < 1 {
			if a.home.HeroPrevious >= 0 && a.home.HeroPrevious < len(a.home.Heroes) && a.home.HeroPrevious != index {
				previous := a.home.Heroes[a.home.HeroPrevious]
				if image := a.homeHeroImage(previous, int(contentWidth)); image != nil {
					ui.Image(c, image).Absolute().Top(0).Left(0).Fill().Fit(ui.Cover)
				}
			}
			c.AnimationFrame()
		}
		if image := a.homeHeroImage(item, int(contentWidth)); image != nil {
			ui.Image(c, image).Absolute().Top(0).Left(0).Fill().Fit(ui.Cover).Opacity(fade)
		}
		ui.Box(c).Absolute().Top(0).Left(0).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
			p.FillGradient(r, ui.LinearGradient{From: ui.RGBA(13, 15, 18, 0), To: ui.RGBA(13, 15, 18, 0.92), Angle: 180}, 0)
		})
		body := actionButton(c.Key("home-hero-detail"), "").Absolute().Top(0).Left(0).Fill().Padding(0).BorderWidth(0).Background(ui.Transparent).Label("查看 " + item.Title + " 详情")
		body.Children(func() {
			fontSize, logoHeight, synopsisLines := float32(32), float32(64), 3
			if height < 320 {
				fontSize, logoHeight, synopsisLines = 26, 48, 2
			}
			infoWidth := min(float32(760), max(float32(1), contentWidth-48))
			ui.Column(c).Absolute().Bottom(56).Left(24).Width(infoWidth).Gap(8).Children(func() {
				ui.Column(c).FillWidth().Height(logoHeight).Justify(ui.End).Children(func() {
					if logo := a.imageForURL(item.Logo, 240, int(logoHeight)); logo != nil {
						ui.Image(c, logo).Size(min(float32(240), infoWidth), logoHeight).Fit(ui.Contain)
					} else {
						ui.Text(c, item.Title).FillWidth().Height(fontSize + 8).FixedLineHeight(fontSize + 8).FontSize(fontSize).Bold().TextColor(ui.Hex("#ffffff")).SingleLine()
					}
				})
				if metadata := homeHeroMetadata(item); metadata != "" {
					ui.Text(c, metadata).FillWidth().Height(20).FixedLineHeight(20).FontSize(14).Bold().TextColor(ui.RGBA(255, 255, 255, 0.92)).SingleLine()
				}
				if item.Overview != "" {
					ui.Text(c, item.Overview).FillWidth().FontSize(14).FixedLineHeight(20).TextColor(ui.RGBA(255, 255, 255, 0.86)).MaxLines(synopsisLines)
				}
			})
			ui.Text(c, "查看详情 ›").Absolute().Bottom(20).Left(24).FontSize(13).Bold().TextColor(ui.Hex("#ffffff"))
		})
		if body.Clicked() {
			a.openDetail(item)
		}
		if len(a.home.Heroes) > 1 {
			for _, direction := range []int{-1, 1} {
				label, icon := "上一张海报", "back"
				right := float32(60)
				if direction > 0 {
					label, icon = "下一张海报", "forward"
					right = 16
				}
				button := actionButton(c.Key(fmt.Sprintf("home-hero-arrow-%d", direction)), "").Absolute().Bottom(12).Right(right).Size(36, 36).Padding(0).Center().Radius(8).BorderWidth(0).Background(ui.RGBA(19, 22, 27, 0.72)).TextColor(ui.RGBA(255, 255, 255, 0.85)).Label(label)
				if button.Hovered() {
					button.Background(ui.RGBA(255, 255, 255, 0.18)).TextColor(ui.Hex("#ffffff"))
				}
				button.Children(func() {
					if icon == "back" {
						ui.Icon(c, playerOverlayIcons["back"]).Size(18, 18)
					} else {
						ui.Icon(c, homeNextIcon).Size(18, 18)
					}
				})
				if button.Clicked() {
					a.selectHomeHero((index+direction+len(a.home.Heroes))%len(a.home.Heroes), c.Now())
				}
			}
		}
		if a.home.HeroErr != "" {
			if actionButton(c.Key("home-hero-retry"), "重试").Absolute().Top(12).Right(12).Disabled(a.home.HeroLoading).Clicked() {
				a.loadHomeHeroes(true)
			}
		}
		if len(a.home.Heroes) < 2 {
			return
		}
		dotsWidth := float32(len(a.home.Heroes)*24 - 4)
		ui.Row(c).Absolute().Bottom(20).Left((contentWidth - dotsWidth) / 2).Gap(4).Children(func() {
			for i := range a.home.Heroes {
				button := actionButton(c.Key(fmt.Sprintf("home-hero-dot-%d", i)), "").Size(20, 20).Padding(0).BorderWidth(0).Background(ui.Transparent).Label(fmt.Sprintf("显示第 %d 张海报", i+1))
				button.Children(func() {
					color, w := ui.RGBA(255, 255, 255, 0.35), float32(6)
					if i == index {
						color, w = ui.Hex("#ffffff"), 16
					}
					ui.Box(c).Size(w, 4).Radius(2).Background(color)
				})
				if button.Clicked() {
					a.selectHomeHero(i, c.Now())
				}
			}
		})
	})
	if fade >= 1 && len(a.home.Heroes) > 1 {
		a.homeHeroImage(a.home.Heroes[(index+1)%len(a.home.Heroes)], int(contentWidth))
	}
}

func homeHeroMetadata(item MediaItem) string {
	parts := make([]string, 0, 5)
	if item.Rating != "" {
		parts = append(parts, "★ "+item.Rating)
	}
	if item.Year != "" {
		parts = append(parts, item.Year)
	}
	if len(item.Countries) > 0 {
		parts = append(parts, strings.Join(item.Countries, " / "))
	}
	if len(item.Genres) > 0 {
		parts = append(parts, strings.Join(item.Genres, "、"))
	}
	return strings.Join(parts, "  ·  ")
}

func (a *appState) homeContinueCard(c *ui.Context, item ContinueWatchingItem, width float32) {
	media := item.Media
	height := width / homeArtworkAspect
	loading := a.playbackLoading && a.playbackLoadingID == item.RecordGUID
	failed := a.playbackFailedID != "" && a.playbackFailedID == item.RecordGUID
	label := "继续观看 " + media.Title
	if failed {
		label = "重试播放 " + media.Title
	}
	ui.Column(c.Key("home-continue:" + item.RecordGUID)).Width(width).Shrink(0).Gap(8).Children(func() {
		button := actionButton(c.Key("resume:"+item.RecordGUID), "").Size(width, height).Padding(0).BorderWidth(0).Radius(10).Clip().Background(c.Theme().Surface).Border(1, c.Theme().Border).Label(label)
		button.Children(func() {
			image := a.imageForURL(media.Backdrop, int(width), int(height))
			if image == nil {
				image = a.imageFor(media, int(width), int(height))
			}
			if image != nil {
				ui.Image(c, image).Size(width, height).Fit(ui.Cover)
			}
			ui.Box(c).Absolute().Bottom(0).Left(0).Width(width).Height(68).Draw(func(p *ui.Painter, r ui.Rect) {
				p.FillGradient(r, ui.LinearGradient{From: ui.RGBA(13, 15, 18, 0), To: ui.RGBA(13, 15, 18, 0.88), Angle: 180}, 0)
			})
			ui.Text(c, formatClock(item.Position)+" / "+formatClock(item.Duration)).Absolute().Bottom(24).Right(12).FontSize(12).Bold().TextColor(ui.Hex("#ffffff"))
			ui.Box(c).Absolute().Bottom(12).Left(12).Right(12).Height(4).Draw(func(p *ui.Painter, r ui.Rect) {
				p.Fill(r, ui.RGBA(255, 255, 255, 0.32), 2)
				progress := float32(0)
				if item.Duration > 0 && !math.IsNaN(item.Duration) && !math.IsNaN(item.Position) {
					progress = float32(max(0, min(1, item.Position/item.Duration)))
				}
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * progress, H: r.H}, movieColors.accent.Mix(ui.RGB(255, 255, 255), 0.25), 2)
			})
			if loading {
				ui.Box(c).Absolute().Top(height/2-19).Left(width/2-19).Size(38, 38).Center().Radius(19).Background(ui.RGBA(13, 15, 18, 0.75)).Border(1, ui.RGBA(255, 255, 255, 0.20)).Children(func() {
					// Spinner draws with Theme.TextMuted, rather than TextColor.
					// Scope a high-contrast color to this progress indicator only.
					theme := c.Theme()
					spinnerTheme := *theme
					spinnerTheme.TextMuted = ui.Hex("#ffffff")
					c.SetTheme(&spinnerTheme)
					ui.Spinner(c).Size(22, 22).Label("正在准备播放，点击卡片取消")
					c.SetTheme(theme)
				})
			} else if failed {
				ui.Text(c, "播放失败，点击重试").Absolute().Top(12).Left(12).Padding(6, 8).
					Radius(8).Background(ui.RGBA(13, 15, 18, 0.90)).FontSize(12).Bold().TextColor(ui.Hex("#ffffff"))
			} else {
				play := ui.Box(c).Absolute().Top(12).Left(12).Size(32, 32).Center().Radius(8).Background(ui.RGBA(13, 15, 18, 0.72))
				if button.Hovered() {
					play.Background(ui.RGBA(13, 15, 18, 0.90))
				}
				play.Children(func() { ui.Icon(c, playerOverlayIcons["play"]).Size(16, 16).TextColor(ui.Hex("#ffffff")) })
			}
		})
		if button.Clicked() {
			if loading {
				a.cancelPlaybackLoading()
			} else {
				a.playContinue(item)
			}
		}
		ui.Row(c).Width(width).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				ui.Text(c, media.Title).FontSize(14).Bold().SingleLine()
				if subtitle := homeContinueSubtitle(media); subtitle != "" {
					ui.Text(c, subtitle).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine()
				}
			})
			detail := actionButton(c.Key("resume-detail:"+item.RecordGUID), "").Size(30, 30).Padding(0).BorderWidth(0).Background(ui.Transparent).TextColor(c.Theme().TextMuted).Label("查看 " + media.Title + " 详情")
			detail.Children(func() { ui.Icon(c, homeDetailIcon).Size(18, 18) })
			if detail.Clicked() {
				a.openContinueDetail(item)
			}
		})
	})
}

func homeContinueSubtitle(item MediaItem) string {
	parts := make([]string, 0, 3)
	if item.SeriesTitle != "" && item.SeriesTitle != item.Title {
		parts = append(parts, item.SeriesTitle)
	}
	if item.SeasonNumber > 0 {
		parts = append(parts, fmt.Sprintf("第 %d 季", item.SeasonNumber))
	}
	if item.EpisodeNumber > 0 {
		parts = append(parts, fmt.Sprintf("第 %d 集", item.EpisodeNumber))
	}
	if len(parts) == 0 {
		return item.Subtitle()
	}
	return strings.Join(parts, " · ")
}

func (a *appState) homeContinueGrid(c *ui.Context) {
	if len(a.home.Continue) == 0 {
		ui.Column(c).Grow(1).FillHeight().FillWidth().Padding(movieTitleBarHeight+16, 0, 0, 0).Gap(16).Children(func() {
			a.homeContinueGridHeader(c)
			a.homeContinueEmpty(c, 0)
		})
		return
	}

	ui.Box(c.Key("home-continue-grid-page")).Grow(1).Fill().Clip().Children(func() {
		contentTop := float32(movieTitleBarHeight + 16 + 38 + 16)
		grid := ui.GridView(c, &a.home.Grid, len(a.home.Continue), 240, 198, func(i int) {
			if i < len(a.home.Continue) {
				a.homeContinueCard(c, a.home.Continue[i], 240)
			}
		}).Absolute().Top(0).Left(0).Right(0).Bottom(0).Padding(contentTop, 0, 0, 0)
		bindSmoothScroll(grid, &a.home.GridScroll)
		bindSoftScrollEdges(grid, &a.home.GridScroll, c.Theme().Background)

		header := ui.Row(c).Absolute().Top(float32(movieTitleBarHeight+16) - a.home.GridScroll.Y).Left(0).Right(0).
			Height(38).FillWidth().Gap(10).AlignItems(ui.Center)
		header.Children(func() { a.homeContinueGridHeader(c) })
	})
}

func (a *appState) homeContinueGridHeader(c *ui.Context) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		back := actionButton(c.Key("home-continue-back"), "").Size(34, 34).Padding(0).BorderWidth(0).Background(ui.Transparent).Label("返回首页")
		back.Children(func() { ui.Icon(c, playerOverlayIcons["back"]).Size(18, 18) })
		if back.Clicked() {
			a.home.AllContinue = false
		}
		ui.Text(c, fmt.Sprintf("继续观看 · %d", len(a.home.Continue))).FontSize(22).Bold().Grow(1)
		if a.home.ContinueDetailLoading {
			ui.Text(c, "正在读取详情…").FontSize(12).TextColor(c.Theme().TextMuted).SingleLine()
		} else if a.home.ContinueDetailErr != "" {
			ui.Text(c, "详情读取失败").FontSize(12).TextColor(c.Theme().TextMuted).SingleLine()
			if actionButton(c.Key("home-continue-detail-retry"), "重试详情").Clicked() {
				a.openContinueDetail(a.home.ContinueDetailRecord)
			}
		}
		if a.home.ContinueErr != "" && len(a.home.Continue) > 0 {
			if actionButton(c.Key("home-continue-retry"), "重试").Clicked() {
				a.loadContinueWatching(true)
			}
		}
	})
}
