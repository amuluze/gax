package ui

import (
	"github.com/amu/gax/sdk/message"
	kui "github.com/amuluze/kite/ui"
)

type pendingModalRow struct {
	pid     message.PromptID
	text    string
	claimed bool
	order   int
}

type stagedModalRow struct {
	id     message.InputID
	text   string
	origin string
}

func (a *DesktopApp) buildSessionDialogs() {
	// 管理待发 480 modal (pg-queue / pg-queue-staged).
	qOpen, qClose := dialogBoolBridge(
		func() bool {
			_ = a.ActiveIDSig.Get()
			ctrl := a.ActiveCtrl()
			return ctrl != nil && ctrl.ShowPendingPanelSig.Get()
		},
		func(v bool) {
			if !v {
				if ctrl := a.ActiveCtrl(); ctrl != nil {
					ctrl.ShowPendingPanelSig.Set(false)
				}
			}
		},
	)
	qHost := kui.Column().Width(0).Height(0).Key("queue-dialog-host")
	qHost.Dialog(qOpen, kui.DialogOptions{Title: "", Width: 480, CloseOnScrim: false, OnClose: qClose}, func() {
		ctrl := a.ActiveCtrl()
		if ctrl == nil {
			return
		}
		closeModal := func() { ctrl.ShowPendingPanelSig.Set(false) }
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("pg-queue-modal")
		box.Children(func() {
			a.modalHeader("管理待发", closeModal, "btn-close-pending-modal")

			sc := kui.Scroll().FillWidth().MaxHeight(380)
			sc.Children(func() {
				body := kui.Column().FillWidth().Gap(10)
				body.Children(func() {
					// Pending steer section (pg-queue).
					kui.Show(func() bool { return len(ctrl.SnapSig.Get().Pending) > 0 }, func() {
						sec := kui.Column().FillWidth().Gap(10)
						sec.Children(func() {
							sum := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
							sum.Children(func() {
								kui.Column().Width(7).Height(7).Radius(RadiusPill).Background(func() kui.Color { return a.activePaletteOnUI().Warn })
								kui.Text(func() string { return "待发 " + itoa(len(ctrl.SnapSig.Get().Pending)) + " 条" }).
									FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
								kui.Spacer()
								kui.Text("按序投递").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
							kui.Text("投递在下一个安全边界生效；已发出的请求不会重写。").FontSize(a.fs(FontXS)).
								Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })

							card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
								Radius(RadiusCard).PadXY(12, 10).Gap(10).Key("pg-queue")
							card.Children(func() {
								gh := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
								gh.Children(func() {
									t := kui.Text(func() string { return "调整方向 · " + itoa(len(ctrl.SnapSig.Get().Pending)) + " 条" }).
										FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
									semibold(t)
									kui.Spacer()
									kui.Text("下一安全边界生效").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
								})
								kui.Each(func() []pendingModalRow {
									ps := ctrl.SnapSig.Get().Pending
									out := make([]pendingModalRow, 0, len(ps))
									for i, p := range ps {
										out = append(out, pendingModalRow{pid: p.Receipt.ID, text: p.Text, claimed: p.Claimed, order: i + 1})
									}
									return out
								}, func(r pendingModalRow) string { return string(r.pid) }, func(r pendingModalRow) {
									row := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
									row.Children(func() {
										info := kui.Column().Grow(1).Gap(2)
										info.Children(func() {
											kui.Text(r.text).FontSize(a.fs(FontMD)).MaxLines(1, true).Ellipsis("…").
												Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
											kui.Text("顺序 " + itoa(r.order) + " · 调整方向").FontSize(a.fs(FontXS)).
												Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
										})
										if r.claimed {
											kui.Text("已认领").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
										} else {
											wb := kui.Button("撤回").Height(28).PadXY(10, 0).Radius(RadiusItem).FontSize(a.fs(FontSM)).
												Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
												Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).
												Key("withdraw-" + string(r.pid)).
												OnClick(func() { ctrl.CancelPendingInput(r.pid, false) })
											medium(wb)
										}
									})
								})
							})
							kui.Text("已写入历史的输入不可撤回；暂存项不计入待发，可编辑、移除或重新提交。").FontSize(a.fs(FontXS)).
								Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
						})
					})

					// Staged section (pg-queue-staged).
					kui.Show(func() bool { return len(ctrl.SnapSig.Get().Staged) > 0 }, func() {
						sec := kui.Column().FillWidth().Gap(10)
						sec.Children(func() {
							sum := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
							sum.Children(func() {
								t := kui.Text(func() string { return "暂存 " + itoa(len(ctrl.SnapSig.Get().Staged)) + " 条" }).
									FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
								medium(t)
								kui.Spacer()
								kui.Text("不会自动执行").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
							kui.Text("会话已停止，这些输入尚未投递。编辑、移除或重新提交后才会再次进入待发。").FontSize(a.fs(FontXS)).
								Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })

							card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
								Radius(RadiusCard).PadXY(12, 10).Gap(10).Key("pg-queue-staged")
							card.Children(func() {
								kui.Each(func() []stagedModalRow {
									ss := ctrl.SnapSig.Get().Staged
									out := make([]stagedModalRow, 0, len(ss))
									for _, st := range ss {
										origin := "来自 调整方向 · 未投递"
										if st.OriginPromptID == "" {
											origin = "来自 上次任务 · 未提交"
										}
										out = append(out, stagedModalRow{id: st.InputID, text: st.Text, origin: origin})
									}
									return out
								}, func(r stagedModalRow) string { return string(r.id) }, func(r stagedModalRow) {
									// Recover full StagedInput value for ResubmitStaged (OriginPromptID trace preserved).
									var st message.StagedInput
									for _, cur := range ctrl.SnapSig.Peek().Staged {
										if cur.InputID == r.id {
											st = cur
											break
										}
									}
									if st.InputID == "" {
										st = message.StagedInput{InputID: r.id, Text: r.text}
									}
									draft := ctrl.StagedDraft(st.InputID, st.Text)
									editing := kui.NewSignal(false)
									itemCol := kui.Column().FillWidth().Gap(6)
									itemCol.Children(func() {
										kui.Show(func() bool { return !editing.Get() }, func() {
											kui.Text(func() string { return draft.Get() }).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
										}, func() {
											a.modalTextInput(draft, "")
										})
										rr := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
										rr.Children(func() {
											kui.Text(r.origin).FontSize(a.fs(FontXS)).Grow(1).
												Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
											a.secBtn(func() string {
												if editing.Get() {
													return "完成"
												}
												return "编辑"
											}, "edit-staged-"+string(r.id), func() { editing.Set(!editing.Peek()) })
											rm := kui.Button("移除").Height(28).PadXY(10, 0).Radius(RadiusItem).FontSize(a.fs(FontSM)).
												Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
												Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed }).
												Key("remove-staged-" + string(r.id)).
												OnClick(func() { ctrl.RemoveStaged(st.InputID) })
											medium(rm)
											a.priBtn(func() string { return "重新提交" }, "resubmit-staged-"+string(r.id), func() {
												ctrl.ResubmitStaged(st, draft.Peek())
											})
										})
									})
								})
							})
							kui.Show(func() bool { return len(ctrl.SnapSig.Get().Pending) == 0 }, func() {
								kui.Text("重新提交会作为新的输入发送，不影响输入框里的草稿。").FontSize(a.fs(FontXS)).
									Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							})
						})
					})

					// Restore batches (待领取).
					kui.Show(func() bool { return len(ctrl.SnapSig.Get().Restores) > 0 }, func() {
						sec := kui.Column().FillWidth().Gap(8)
						sec.Children(func() {
							kui.Text(func() string { return "待领取 " + itoa(len(ctrl.SnapSig.Get().Restores)) + " 批" }).FontSize(a.fs(FontXS)).
								Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							kui.Each(func() []string {
								rs := ctrl.SnapSig.Get().Restores
								ids := make([]string, 0, len(rs))
								for _, rb := range rs {
									ids = append(ids, rb.ID)
								}
								return ids
							}, func(id string) string { return id }, func(id string) {
								row := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8).Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
									Radius(RadiusItem).PadXY(12, 10)
								row.Children(func() {
									kui.Text("待领取 " + id).FontSize(a.fs(FontSM)).Grow(1).
										Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
									a.secBtn(func() string { return "转入暂存" }, "restore-stage-"+id, func() {
										ctrl.ResolveRestore(id, true, "")
									})
									a.secBtn(func() string { return "合并到草稿" }, "restore-merge-"+id, func() {
										merged := ctrl.DraftSig.Peek()
										for _, rb := range ctrl.SnapSig.Peek().Restores {
											if rb.ID != id {
												continue
											}
											for _, it := range rb.Items {
												if merged != "" {
													merged += "\n"
												}
												merged += it.Text
											}
										}
										ctrl.ResolveRestore(id, false, merged)
									})
								})
							})
						})
					})

					kui.Show(func() bool {
						s := ctrl.SnapSig.Get()
						return len(s.Pending) == 0 && len(s.Staged) == 0 && len(s.Restores) == 0
					}, func() {
						kui.Text("当前没有待发或暂存的输入。").FontSize(a.fs(FontXS)).
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					})
				})
			})
		})
	})
}
