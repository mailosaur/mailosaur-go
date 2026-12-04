package mailosaur

import (
	"time"
)

// FilesService provides operations for downloading the raw content associated with a
// message — file attachments, the full EML source of an email, and rendered email previews.
// Accessed via the Files field of MailosaurClient.
type FilesService struct {
	client *MailosaurClient
}

// GetAttachment downloads a single attachment. The id argument is the identifier of the
// required attachment, and it returns a byte slice containing the attachment's binary content.
func (s *FilesService) GetAttachment(id string) ([]byte, error) {
	result, err := s.client.HttpGet(nil, "api/files/attachments/"+id)
	return result.([]byte), err
}

// GetEmail downloads an EML file representing the specified email. The id argument is the
// identifier of the required message, and it returns a byte slice containing the raw EML
// content of the email.
func (s *FilesService) GetEmail(id string) ([]byte, error) {
	result, err := s.client.HttpGet(nil, "api/files/email/"+id)
	return result.([]byte), err
}

// GetPreview downloads a screenshot of your email rendered in a real email client. The id
// argument is the identifier of the required preview, and it returns a byte slice containing
// the preview screenshot image. It returns a mailosaurError with error type preview_timeout
// if the preview is not generated within the time limit.
func (s *FilesService) GetPreview(id string) ([]byte, error) {
	timeout := 120 * time.Second
	pollCount := 0
	startTime := s.client.hooks.now()

	for {
		result, delayHeader, err := s.client.executeRequestWithDelayHeader(nil, "GET", "api/files/screenshots/"+id, nil, 200)

		if err == nil {
			return result.([]byte), nil
		}

		// Check if it's a mailosaur error and if the status code is 202 (still processing)
		if mailosaurErr, ok := err.(*mailosaurError); ok {
			if mailosaurErr.HttpStatusCode == 202 {
				// Continue polling
			} else if mailosaurErr.HttpStatusCode == 410 {
				return nil, &mailosaurError{
					Message:   "Permanently expired or deleted.",
					ErrorType: "gone",
					HttpStatusCode: 410,
					HttpResponseBody: mailosaurErr.HttpResponseBody,
				}
			} else {
				// Other errors should be returned immediately
				return nil, err
			}
		} else {
			return nil, err
		}

		delay := pollDelay(delayHeader, pollCount)
		pollCount++

		// Stop if timeout will be exceeded
		elapsed := s.client.hooks.now().Sub(startTime).Truncate(time.Millisecond)
		if delay > timeout-elapsed {
			err := &mailosaurError{
				Message:   "An email preview was not generated in time. The email client may not be available, or the preview ID [" + id + "] may be incorrect.",
				ErrorType: "preview_timeout",
			}
			return nil, err
		}

		s.client.hooks.sleep(delay)
	}
}
