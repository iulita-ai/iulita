package telegram

import "time"

// RetryDelay backs off from one second to a minute while respecting a
// longer delay explicitly supplied by Telegram. Attempts are zero-based.
func RetryDelay(attempt int, minimum time.Duration) time.Duration {
	delay := time.Minute
	if attempt < 6 {
		delay = time.Second << max(0, attempt)
	}
	return max(minimum, delay)
}
