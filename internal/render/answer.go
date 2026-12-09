package render

// AnswerMarkdown preserves the answer mirror's title, body, retrieval text, and
// appended newline.
func AnswerMarkdown(title, body, retrievalText string) string {
	if retrievalText == "" {
		return "# " + title + "\n\n" + body + "\n"
	}
	return "# " + title + "\n\n" + body + "\n\n" + retrievalText + "\n"
}
