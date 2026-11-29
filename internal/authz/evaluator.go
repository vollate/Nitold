package authz

import "github.com/google/uuid"

func (p UserPolicy) admin() bool { return p.Status == "active" && p.Role == RoleAdmin }
func (p UserPolicy) scoped() bool {
	return p.Status == "active" && (p.Role == RoleManager || p.Role == RoleUser)
}

func (p UserPolicy) HasLibraryRead(libID uuid.UUID) bool {
	_, ok := p.Libraries[libID]
	return p.admin() || (p.scoped() && ok)
}
func (p UserPolicy) HasLibraryManage(libID uuid.UUID) bool {
	return p.admin() || (p.Status == "active" && p.Role == RoleManager && p.Libraries[libID].CanManage)
}
func (v visibility) visible(defaultVisible bool, labelID, namespaceID int64) bool {
	return !v.denied.matches(labelID, namespaceID) && (v.allowed.matches(labelID, namespaceID) || (defaultVisible && !v.gated.matches(labelID, namespaceID)))
}
func (p UserPolicy) LabelVisible(libID uuid.UUID, labelID, namespaceID int64) bool {
	if p.admin() {
		return true
	}
	if !p.HasLibraryRead(libID) {
		return false
	}
	return p.visibility(libID).visible(p.Libraries[libID].DefaultLabelVisible, labelID, namespaceID)
}
func (p UserPolicy) CanReadArchive(libID uuid.UUID, status string, labels []Label) bool {
	if p.admin() {
		return true
	}
	if status != "ready" || !p.HasLibraryRead(libID) {
		return false
	}
	d := p.Libraries[libID].DefaultLabelVisible
	if len(labels) == 0 {
		return d
	}
	v := p.visibility(libID)
	for _, l := range labels {
		if !v.visible(d, l.LabelID, l.NamespaceID) {
			return false
		}
	}
	return true
}
func (p UserPolicy) CanManageArchive(libID uuid.UUID, status string, labels []Label) bool {
	return p.HasLibraryManage(libID) && p.CanReadArchive(libID, status, labels)
}
