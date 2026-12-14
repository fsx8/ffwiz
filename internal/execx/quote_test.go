package execx

import "testing"

func TestShellQuote(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"-i", "-i"},
		{"/path/to/video_1.mp4", "/path/to/video_1.mp4"},
		{"setpts=PTS/2", "setpts=PTS/2"},
		{"my movie.mp4", "'my movie.mp4'"},
		{"it's a movie.mkv", `'it'\''s a movie.mkv'`},
		{"[0:v]setpts=PTS/2[v];[0:a:0]atempo=2.0[a0]", "'[0:v]setpts=PTS/2[v];[0:a:0]atempo=2.0[a0]'"},
		{"$HOME/a;b", "'$HOME/a;b'"},
	}
	for _, c := range cases {
		if got := ShellQuote(c.in); got != c.want {
			t.Fatalf("ShellQuote(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCmdStringQuotesArgs(t *testing.T) {
	cmd := Cmd{
		Name: "ffmpeg",
		Args: []string{"-i", "my clip's.mp4", "-vf", "scale=w=1280:h=-2", "-y", "out file.mp4"},
	}
	want := `ffmpeg -i 'my clip'\''s.mp4' -vf scale=w=1280:h=-2 -y 'out file.mp4'`
	if got := cmd.String(); got != want {
		t.Fatalf("Cmd.String() =\n  %s\nwant:\n  %s", got, want)
	}
}
