// Copyright (C) by Ubaldo Porcheddu <ubaldo@eja.it>

package acta

const (
	PropTime = iota
	PropPlace
	PropLink
)

type propDef struct {
	Label string
	Kind  int
}

var propDefs = map[int]propDef{
	569:   {"Date of birth", PropTime},
	570:   {"Date of death", PropTime},
	571:   {"Inception", PropTime},
	575:   {"Time of discovery", PropTime},
	576:   {"Dissolution date", PropTime},
	577:   {"Publication date", PropTime},
	580:   {"Start time", PropTime},
	582:   {"End time", PropTime},
	585:   {"Point in time", PropTime},
	729:   {"Service entry", PropTime},
	730:   {"Service retirement", PropTime},
	746:   {"Date of disappearance", PropTime},
	1191:  {"Date of first performance", PropTime},
	1249:  {"Time of earliest written record", PropTime},
	1319:  {"Earliest date", PropTime},
	1326:  {"Latest date", PropTime},
	1619:  {"Date of official opening", PropTime},
	2031:  {"Work period start", PropTime},
	2032:  {"Work period end", PropTime},
	2669:  {"Discontinued date", PropTime},
	2754:  {"Production date", PropTime},
	3999:  {"Date of official closure", PropTime},
	5204:  {"Floruit", PropTime},
	6949:  {"Announcement date", PropTime},
	7124:  {"Date of first flight", PropTime},
	7125:  {"Date of latest flight", PropTime},
	7588:  {"Commissioning", PropTime},
	7589:  {"Decommissioning", PropTime},
	9667:  {"Combat start", PropTime},
	10135: {"Combat end", PropTime},
	625:   {"Coordinate location", PropPlace},
	19:    {"Place of birth", PropLink},
	20:    {"Place of death", PropLink},
}

func PropLabel(code int) string {
	return propDefs[code].Label
}

func PropKind(code int) int {
	if d, ok := propDefs[code]; ok {
		return d.Kind
	}
	return -1
}
