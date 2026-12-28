//go:build darwin || linux

package cli

import (
	"strings"
	"testing"

	"github.com/locusipse/legatus/internal/fakehost"
)

// forgetDesign takes the design out of every recorded review, as one recorded
// before a review kept it has none.
const forgetDesign = `import json,sqlite3,sys
db=sqlite3.connect(sys.argv[1]+"/.legatus/centurion/data/centurion.db",timeout=30)
changed=0
for (table,) in db.execute("select name from sqlite_master where type='table'").fetchall():
    for column in [c[1] for c in db.execute('pragma table_info("%s")'%table)]:
        try: rows=db.execute('select rowid,"%s" from "%s"'%(column,table)).fetchall()
        except sqlite3.OperationalError: continue # a table with no rowid
        for row,value in rows:
            if not isinstance(value,(str,bytes)): continue
            text=value.decode("utf-8","surrogateescape") if isinstance(value,bytes) else value
            try: kept=json.loads(text)
            except ValueError: continue
            if not (isinstance(kept,dict) and "reviewed" in kept and "graph" in kept): continue
            del kept["graph"]
            new=json.dumps(kept)
            db.execute('update "%s" set "%s"=? where rowid=?'%(table,column),(new.encode() if isinstance(value,bytes) else new,row))
            print(table,column)
            changed+=1
db.commit()
print("changed",changed)
`

// A recorded review that does not say which design it was of is not patched
// from: a new review is offered, which keeps what the old one found, and the
// finding is patched after it.
func TestAReviewThatKeptNoDesignIsMadeAgain(t *testing.T) {
	declined := map[string]string{"shelf.model": "no"}
	w := newInstall(t, fakehost.Replies{Wrong: declined, Reviews: reviews(found(breaks("shelf.model", "")))})
	_, repo := w.shelf(part{name: "model"})
	term := w.begin(repo)
	approve(term)
	term.Exit()
	w.write("forget.py", forgetDesign)
	if out := w.run(repo, "python3", w.root+"/forget.py", w.root); strings.Contains(out, "changed 0") {
		t.Fatal(out)
	}
	// The new reviewer says nothing of the old finding, so it stays.
	w.replies(fakehost.Replies{Wrong: declined, Reviews: reviews(found())})
	term = w.begin(repo)
	approve(term)
	term.Exit()
	says(t, term, "does not say which design", "Wrong in shelf.model")
	if got := w.result(repo).Review; !got.Reviewed || got.Ready {
		t.Fatalf("%+v\n%s", got, term.Text())
	}
	w.replies(fakehost.Replies{Patch: patched("shelf.model"), Reviews: reviews(found())})
	term = w.begin(repo)
	approve(term)
	term.Exit()
	if got := w.result(repo).Review; !got.Ready || !strings.Contains(flat(term.Text()), "Patched shelf.model") {
		t.Errorf("%+v\n%s", got, term.Text())
	}
}
