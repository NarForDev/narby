package tui

import (
	"reflect"
	"testing"
)

func TestParsePatch(t *testing.T) {
	patch := `diff --git a/greet.py b/greet.py
index 1111111..2222222 100644
--- a/greet.py
+++ b/greet.py
@@ -2,3 +2,4 @@ def main():
 a
-b
+B
+c
 d
diff --git a/new.txt b/new.txt
new file mode 100644
--- /dev/null
+++ b/new.txt
@@ -0,0 +1 @@
+hello
\ No newline at end of file
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
--- a/gone.txt
+++ /dev/null
@@ -1 +0,0 @@
-bye
diff --git a/logo.png b/logo.png
Binary files a/logo.png and b/logo.png differ
diff --git "a/sp\303\251cial.txt" "b/sp\303\251cial.txt"
--- "a/sp\303\251cial.txt"
+++ "b/sp\303\251cial.txt"
@@ -1 +1 @@
-x
+y
`
	got := parsePatch(patch)
	want := []patchFile{
		{path: "greet.py", lines: []patchLine{
			{kind: '@', text: "@@ -2,3 +2,4 @@ def main():"},
			{kind: ' ', text: "a", old: 2, new: 2},
			{kind: '-', text: "b", old: 3},
			{kind: '+', text: "B", new: 3},
			{kind: '+', text: "c", new: 4},
			{kind: ' ', text: "d", old: 4, new: 5},
		}},
		{path: "new.txt", lines: []patchLine{
			{kind: '@', text: "@@ -0,0 +1 @@"},
			{kind: '+', text: "hello", new: 1},
			{kind: '\\', text: " No newline at end of file"},
		}},
		{path: "gone.txt", lines: []patchLine{
			{kind: '@', text: "@@ -1 +0,0 @@"},
			{kind: '-', text: "bye", old: 1},
		}},
		{path: "logo.png", binary: true},
		{path: "spécial.txt", lines: []patchLine{
			{kind: '@', text: "@@ -1 +1 @@"},
			{kind: '-', text: "x", old: 1},
			{kind: '+', text: "y", new: 1},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsePatch:\n got %+v\nwant %+v", got, want)
	}
	if got := parsePatch(""); len(got) != 0 {
		t.Fatalf("empty patch: %+v", got)
	}
}
