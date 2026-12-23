package tui

func (m *model) scrollBy(delta int) {
	if m.selectedJobIdx() >= 0 {
		m.jobScroll -= delta
	} else {
		m.scroll += delta
	}
	m.clampScroll()
}

func (m *model) pageStep() int {
	width := max(1, m.width)
	height := max(1, m.height)
	panel, _, _, _ := m.renderPanel(width, height)
	header := 1
	if height >= 6 {
		header = 2
	}
	barLines := 0
	if len(m.jobs) > 0 {
		barLines = 1
	}
	return max(1, height-header-barLines-len(panel)-1)
}

func (m *model) clampScroll() {
	step := m.pageStep()
	if idx := m.selectedJobIdx(); idx >= 0 {
		limit := max(0, len(m.renderJobDetail(m.jobs[idx], max(1, m.width)))-step)
		if m.jobScroll > limit {
			m.jobScroll = limit
		}
		if m.jobScroll < 0 {
			m.jobScroll = 0
		}
		return
	}
	limit := max(0, len(m.rows())-step)
	if m.scroll > limit {
		m.scroll = limit
	}
	if m.scroll < 0 {
		m.scroll = 0
	}
}
