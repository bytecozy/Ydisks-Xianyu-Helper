package db

import "strings"

// normalizedStatusCandidates 将筛选条件归一化为数据库查询使用的全部兼容状态编码候选集。
func normalizedStatusCandidates(status string) []string {
	status = strings.TrimSpace(status)
	if status == "" || status == "all" {
		return nil
	}
	switch NormalizeOrderStatus(status) {
	case "processing":
		return []string{"processing", "1"}
	case "pending_ship":
		return append([]string(nil), pendingShipStatuses...)
	case "shipped":
		return []string{"shipped", "3"}
	case "completed":
		return []string{"completed", "4"}
	case "refunding":
		return []string{"refunding", "5", "7", "8", "9", "10", "11"}
	case "cancelled":
		return []string{"cancelled", "6", "12"}
	case "unknown":
		return []string{status}
	default:
		return []string{status}
	}
}
