package spustatus

// Limit accepts the JSON number type used by the planner. Only a single
// normalized integer can reach the plugin. Nothing else is forwarded.
func Limit(inputs map[string]any) (int, bool) {
	n, ok := inputs["limit"].(float64)
	if !ok || len(inputs) != 1 || !(n >= 1 && n <= ListMax) || float64(int(n)) != n {
		return 0, false
	}
	return int(n), true
}
