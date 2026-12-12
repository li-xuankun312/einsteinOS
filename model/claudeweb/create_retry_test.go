package claudeweb

import "testing"

func TestAConversationTheServerCouldNotCreateIsAskedAgain(t *testing.T) {
	body := `{"error":{"details":{"error_visibility":"user_facing"},"message":"Conversation could not be created. You can try again.","type":"permission_error"},"type":"error"}`
	if !createRetryable(body) {
		t.Fatal("the server said to try again")
	}
	if createRetryable(`{"error":{"message":"Invalid model","type":"invalid_request_error"}}`) {
		t.Fatal("an invalid request is not asked again")
	}
}
