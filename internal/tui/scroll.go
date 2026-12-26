package tui

func (m *model) scrollBy(delta int) {
	if m.selectedJobIdx() >= 0 {
		m.jobScroll -= delta
	} else {
		m.scroll += delta
	}
	m.clampScroll()
}

func (m *model) page(direction int) {
	if m.permission() {
		p := m.panel(max(1, m.width), max(1, m.height))
		if len(detailRows(m.questions[0].prompt.Detail, max(1, p.width-3))) > m.detailPage {
			m.detailTop = max(0, m.detailTop-direction*m.detailPage)
			return
		}
	}
	m.scrollBy(direction * m.pageStep())
}

func (m *model) pageStep() int {
	return max(1, max(1, m.height)-len(m.panel(max(1, m.width), max(1, m.height)).rows))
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
