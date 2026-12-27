package web

import (
	"embed"
	"html/template"
	"io"
	"io/fs"
)

//go:embed *.html static
var content embed.FS

// Page returns an embedded page. Pages are preloaded once at startup so a
// missing asset fails before the listener opens.
func Page(name string) ([]byte, error) {
	return fs.ReadFile(content, name)
}

func Static() (fs.FS, error) {
	return fs.Sub(content, "static")
}

var messageTemplate = template.Must(template.New("message").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}} · Monitoring</title>
  <link rel="icon" href="/static/icon.svg" type="image/svg+xml">
  <link rel="stylesheet" href="/static/styles.css">
</head>
<body class="centered">
  <main class="card">
    <h1>{{.Title}}</h1>
    <p>{{.Message}}</p>
    <p><a href="/login">Back to sign in</a></p>
  </main>
</body>
</html>
`))

func RenderMessage(w io.Writer, title, message string) error {
	return messageTemplate.Execute(w, struct {
		Title   string
		Message string
	}{Title: title, Message: message})
}
