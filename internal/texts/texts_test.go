package texts

// @relation(REV-047, scope=file)

import "testing"

func TestSay(t *testing.T) {
	german := New("German", map[string]string{"none": "x"})
	for _, one := range []struct{ got, want string }{
		{german.Say("none"), "keine"},
		{german.Say("The review of commit {} is ordered (job {}).", "abc", 7), "Das Review zu Commit abc ist beauftragt (Auftrag 7)."},
		{New("English", nil).Say("The UID {0} also exists at {1}.", "{1}", "{0}"), "The UID {1} also exists at {0}."},
		{New("French", map[string]string{"none": "aucun {}"}).Say("none"), "aucun {}"},
		{New("", nil).Say("{} {5} {x} { }"), "{} {5} {x} { }"},
	} {
		if one.got != one.want {
			t.Errorf("%q instead of %q", one.got, one.want)
		}
	}
	if !IsGerman("deutsch (formal)") || IsGerman("English") {
		t.Error("which language is German?")
	}
}
