package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

type sidebarNodeKind uint8

const (
	sidebarNoNode sidebarNodeKind = iota
	sidebarHideNode
	sidebarChangesNode
	sidebarRoutesNode
	sidebarRouteNode
)

type sidebarNode struct {
	kind  sidebarNodeKind
	route int
}

type sidebarState struct {
	focused         bool
	selected        sidebarNode
	changesExpanded bool
	routesCollapsed bool
	scroll          int
	hits            sidebarHits
}

type sidebarHits struct {
	top  int
	rows map[int]sidebarNode
}

func (m *model) toggleSidebar() {
	if !sidebarEligible(m.width, m.height) {
		return
	}
	m.sidebarHidden = !m.sidebarHidden
	if m.sidebarHidden {
		m.unfocusSidebar()
	} else {
		m.clampSidebarScroll()
	}
	m.clampScroll()
}

func (m *model) sidebarCanFocus() bool {
	return m.sidebarWidth(m.width, m.height) > 0 && !m.viewingDiff() &&
		m.picker == pickerNone && !m.permission() && !m.question() && !m.selecting()
}

func (m *model) sidebarFocused() bool {
	return m.sidebar.focused && m.sidebarCanFocus()
}

func (m *model) focusSidebar() bool {
	if !m.sidebarCanFocus() {
		return false
	}
	m.sidebar.focused = true
	m.normalizeSidebarSelection()
	return true
}

func (m *model) unfocusSidebar() {
	if m.sidebar.focused {
		m.sidebar.focused = false
		m.clampSidebarScroll()
	}
}

func (m *model) sidebarSelected(node sidebarNode) bool {
	return node.kind >= sidebarChangesNode && m.sidebarFocused() && m.sidebar.selected == node
}

func (m *model) sidebarNodes() []sidebarNode {
	var nodes []sidebarNode
	if m.status.Changes.Files > 0 {
		nodes = append(nodes, sidebarNode{kind: sidebarChangesNode})
	}
	if len(m.status.Routes) > 0 {
		nodes = append(nodes, sidebarNode{kind: sidebarRoutesNode})
		if !m.sidebar.routesCollapsed {
			for i := range m.status.Routes {
				nodes = append(nodes, sidebarNode{kind: sidebarRouteNode, route: i})
			}
		}
	}
	return nodes
}

func (m *model) normalizeSidebarSelection() {
	nodes := m.sidebarNodes()
	if slices.Contains(nodes, m.sidebar.selected) {
		return
	}
	m.sidebar.selected = sidebarNode{}
	routes := sidebarNode{kind: sidebarRoutesNode}
	if slices.Contains(nodes, routes) {
		m.sidebar.selected = routes
	} else if len(nodes) != 0 {
		m.sidebar.selected = nodes[0]
	}
}

func (m *model) refreshSidebar(previousRoutes []RouteStatus) {
	selected := m.sidebar.selected
	if selected.kind == sidebarRouteNode && selected.route < len(previousRoutes) {
		role := previousRoutes[selected.route].Role
		routes := m.status.Routes
		if selected.route >= len(routes) || routes[selected.route].Role != role {
			index := slices.IndexFunc(routes, func(route RouteStatus) bool { return route.Role == role })
			m.sidebar.selected = sidebarNode{kind: sidebarRoutesNode}
			if index >= 0 {
				m.sidebar.selected = sidebarNode{kind: sidebarRouteNode, route: index}
			}
		}
	}
	if m.sidebar.focused || m.sidebar.selected.kind != sidebarNoNode {
		m.normalizeSidebarSelection()
	}
	m.clampSidebarScroll()
}

func sidebarCapacity(bodyHeight int) int {
	return bodyHeight - 3
}

func sidebarOffset(scroll, rowCount, capacity int) int {
	return min(max(0, scroll), max(0, rowCount-capacity))
}

func (m *model) sidebarViewport() ([]sidebarRow, int) {
	width := m.sidebarWidth(m.width, m.height)
	if width == 0 {
		return nil, 0
	}
	rows, _, _ := m.sidebarRows(width - 4)
	return rows, sidebarCapacity(m.height - headerRows(m.height) - 1)
}

func (m *model) clampSidebarScroll() {
	if m.sidebarWidth(m.width, m.height) > 0 {
		rows, capacity := m.sidebarViewport()
		m.sidebar.scroll = sidebarOffset(m.sidebar.scroll, len(rows), capacity)
	}
}

func sidebarNodeRow(rows []sidebarRow, node sidebarNode) int {
	return slices.IndexFunc(rows, func(row sidebarRow) bool { return row.node == node })
}

func (m *model) revealSidebarSelection() {
	rows, capacity := m.sidebarViewport()
	node := m.sidebar.selected
	start := sidebarNodeRow(rows, node)
	if node.kind != sidebarNoNode && start >= 0 {
		end := start + 1
		if node.kind == sidebarRouteNode {
			for end < len(rows) && rows[end].node.kind == sidebarNoNode {
				end++
			}
		}
		m.sidebar.scroll = min(start, max(m.sidebar.scroll, end-capacity))
	}
	m.sidebar.scroll = sidebarOffset(m.sidebar.scroll, len(rows), capacity)
}

func (m *model) toggleSidebarSection() {
	switch m.sidebar.selected.kind {
	case sidebarChangesNode:
		m.sidebar.changesExpanded = !m.sidebar.changesExpanded
	case sidebarRoutesNode:
		m.sidebar.routesCollapsed = !m.sidebar.routesCollapsed
	default:
		return
	}
	m.normalizeSidebarSelection()
	m.revealSidebarSelection()
}

func (m *model) moveSidebarSelection(delta int) {
	nodes := m.sidebarNodes()
	rows, capacity := m.sidebarViewport()
	if len(nodes) == 0 {
		m.sidebar.scroll = sidebarOffset(m.sidebar.scroll+delta, len(rows), capacity)
		return
	}

	selected := m.sidebar.selected
	index := slices.Index(nodes, selected)
	next := min(max(0, index+delta), len(nodes)-1)
	changes := sidebarNode{kind: sidebarChangesNode}
	if m.sidebar.changesExpanded && (selected == changes || nodes[next] == changes) {
		start := sidebarNodeRow(rows, changes)
		end := len(rows)
		if routes := sidebarNodeRow(rows, sidebarNode{kind: sidebarRoutesNode}); routes >= 0 {
			end = routes
		}
		if end-start > capacity {
			switch {
			case selected != changes:
				m.sidebar.selected = changes
				m.sidebar.scroll = sidebarOffset(end-capacity, len(rows), capacity)
				return
			case delta > 0 && m.sidebar.scroll+capacity < end:
				m.sidebar.scroll = sidebarOffset(m.sidebar.scroll+1, len(rows), capacity)
				return
			case delta < 0 && m.sidebar.scroll > start:
				m.sidebar.scroll--
				return
			}
		}
	}
	if next == index {
		m.sidebar.scroll = sidebarOffset(m.sidebar.scroll+delta, len(rows), capacity)
		return
	}
	m.sidebar.selected = nodes[next]
	m.revealSidebarSelection()
}

func (m *model) sidebarKey(key string) {
	switch key {
	case "esc":
		m.unfocusSidebar()
	case "up":
		m.moveSidebarSelection(-1)
	case "down":
		m.moveSidebarSelection(1)
	case "enter":
		m.toggleSidebarSection()
	case "pgup", "pgdown":
		rows, capacity := m.sidebarViewport()
		delta := capacity
		if key == "pgup" {
			delta = -delta
		}
		m.sidebar.scroll = sidebarOffset(m.sidebar.scroll+delta, len(rows), capacity)
	case "home", "end":
		nodes := m.sidebarNodes()
		m.sidebar.scroll = 0
		if key == "home" {
			if len(nodes) != 0 {
				m.sidebar.selected = nodes[0]
			}
		} else {
			if len(nodes) != 0 {
				m.sidebar.selected = nodes[len(nodes)-1]
			}
			rows, capacity := m.sidebarViewport()
			m.sidebar.scroll = sidebarOffset(len(rows), len(rows), capacity)
		}
	}
}

func (m *model) sidebarColumn(x int) bool {
	return m.sidebarWidth(m.width, m.height) > 0 && x >= m.mainWidth()+sidebarGap
}

func (m *model) sidebarWheel(button tea.MouseButton) {
	switch button {
	case tea.MouseWheelUp:
		m.sidebar.scroll -= 3
	case tea.MouseWheelDown:
		m.sidebar.scroll += 3
	}
	m.clampSidebarScroll()
}

func (m *model) sidebarClick(msg tea.MouseClickMsg) {
	if msg.Y < headerRows(m.height) || msg.Y >= m.height-1 {
		return
	}
	node := m.sidebar.hits.rows[msg.Y-m.sidebar.hits.top]
	if node.kind == sidebarHideNode && msg.X >= m.width-2-cells(sidebarHideLabel) && msg.X < m.width-2 {
		m.toggleSidebar()
		return
	}
	if !m.focusSidebar() {
		return
	}
	switch node.kind {
	case sidebarChangesNode, sidebarRoutesNode:
		m.sidebar.selected = node
		m.toggleSidebarSection()
	case sidebarRouteNode:
		m.sidebar.selected = node
		m.revealSidebarSelection()
	}
}
