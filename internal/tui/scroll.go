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
	header, barLines := m.chromeRows(width, height, len(panel))
	return max(1, height-header-barLines-len(panel)-1)
}

func (m *model) clampScroll() {
	step := m.pageStep()
	offset, total := &m.scroll, 0
	if idx := m.selectedJobIdx(); idx >= 0 {
		offset, total = &m.jobScroll, len(m.renderJobDetail(m.jobs[idx], max(1, m.width)))
	} else {
		total = len(m.rows())
	}
	*offset = max(0, min(*offset, total-step))
}
