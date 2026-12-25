package match

import "testing"

func TestSame(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		title, subtitle, found string
		author, foundAuthor    string
		want                   bool
	}{
		{"equal", "Project Hail Mary", "", "Project Hail Mary", "Andy Weir", "Andy Weir", true},
		{"article, case and note", "The Martian", "", "martian (Unabridged)", "Andy Weir", "Weir, Andy", true},
		{"series note", "Dune", "", "Dune (Dune, #1)", "Frank Herbert", "Frank Herbert", true},
		{"own subtitle", "Sapiens", "A Brief History of Humankind", "Sapiens: A Brief History of Humankind", "Yuval Noah Harari", "Yuval Noah Harari", true},
		{"initials and accents", "Les Misérables", "", "Les Miserables", "J. R. R. Tolkien", "JRR Tolkien", true},
		{"a sequel is another book", "Dune", "", "Dune Messiah", "Frank Herbert", "Frank Herbert", false},
		{"an unknown subtitle is another book", "Mistborn", "", "Mistborn: The Final Empire", "Brandon Sanderson", "Brandon Sanderson", false},
		{"a study guide has another author", "Dune", "", "Dune", "Frank Herbert", "SuperSummary", false},
		{"no author", "Dune", "", "Dune", "Frank Herbert", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Same(tc.title, tc.subtitle, []string{tc.author}, tc.found, []string{tc.foundAuthor}); got != tc.want {
				t.Fatalf("Same() = %v, want %v", got, tc.want)
			}
		})
	}
}
