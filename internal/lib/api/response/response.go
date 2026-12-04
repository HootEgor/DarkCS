package response

import "DarkCS/internal/lib/clock"

type Response struct {
	Data          interface{} `json:"data,omitempty"`
	Success       bool        `json:"success" validate:"required"`
	StatusMessage string      `json:"status_message"`
	// Code is a stable machine-readable error code (ErrorCode); absent on other responses.
	Code      string `json:"code,omitempty"`
	Timestamp string `json:"timestamp"`
}

func Ok(data interface{}) Response {
	return Response{
		Data:          data,
		Success:       true,
		StatusMessage: "Success",
		Timestamp:     clock.Now(),
	}
}

func Error(message string) Response {
	return Response{
		Success:       false,
		StatusMessage: message,
		Timestamp:     clock.Now(),
	}
}

// ErrorCode is Error with a machine-readable code clients can branch on while showing
// message to the user.
func ErrorCode(code, message string) Response {
	r := Error(message)
	r.Code = code
	return r
}
