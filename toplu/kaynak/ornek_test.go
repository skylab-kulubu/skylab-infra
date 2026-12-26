package kaynak

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/skylab-kulubu/skylab-infra/toplu/urun"
)

type tasiyiciIslev func(*http.Request) (*http.Response, error)

func (f tasiyiciIslev) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func yanit(v any) (*http.Response, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b))}, nil
}

var (
	anaSHA     = strings.Repeat("a", 40)
	anaAgac    = strings.Repeat("1", 40)
	oncekiSHA  = strings.Repeat("b", 40)
	oncekiAgac = strings.Repeat("2", 40)
	uretimSHA  = strings.Repeat("c", 40)
	uretimAgac = strings.Repeat("3", 40)
)

const ornekDepo = "skylab-kulubu/skymail-frontend"

var urunu, _ = urun.Bul("skymail-frontend")

// İki PR production'dan ileride. İmaj ve CI kanıtı yalnız verilen hedef için var.
func sahteGitHub(hedef string) map[string]any {
	type nesne = map[string]any
	commit := func(sha, agac, ebeveyn string, no int) nesne {
		p := []any{}
		if ebeveyn != "" {
			p = append(p, nesne{"sha": ebeveyn})
		}
		return nesne{"sha": sha, "commit": nesne{"tree": nesne{"sha": agac}, "message": fmt.Sprintf("fix: örnek (#%d)\n\naçıklama (#91)", no)}, "parents": p}
	}
	ana := commit(anaSHA, anaAgac, oncekiSHA, 12)
	m := nesne{
		"/branches/main":       nesne{"name": "main", "commit": ana},
		"/branches/production": nesne{"name": "production", "commit": commit(uretimSHA, uretimAgac, "", 99)},
		"/commits":             []any{ana, commit(oncekiSHA, oncekiAgac, strings.Repeat("d", 40), 11), commit(strings.Repeat("d", 40), uretimAgac, "", 10)},
	}
	for _, agac := range []string{anaAgac, oncekiAgac, uretimAgac} {
		m["/git/trees/"+agac] = nesne{"sha": agac, "truncated": false, "tree": []any{nesne{"path": "src/ok.ts", "type": "blob", "sha": strings.Repeat("e", 40)}}}
	}
	for no, sha := range map[int]string{11: oncekiSHA, 12: anaSHA} {
		pr := fmt.Sprintf("/pulls/%d", no)
		m[pr] = nesne{
			"number": no, "merge_commit_sha": sha, "merged": true, "merged_by": nesne{"login": "ornekekip"},
			"user": nesne{"login": "ornekyazar"}, "base": nesne{"ref": "main", "repo": nesne{"full_name": ornekDepo}},
			"head": nesne{"sha": fmt.Sprintf("%040x", no)}, "labels": []any{}, "body": "", "changed_files": 1,
		}
		m[pr+"/files"] = []any{nesne{"filename": "src/ok.ts", "status": "modified"}}
		m[fmt.Sprintf("/issues/%d/events", no)] = []any{}
	}
	var kosular []any
	for i, ad := range []string{"Checks", "GHCR"} {
		id := 21 + i
		kosular = append(kosular, nesne{
			"id": id, "run_number": 14, "run_attempt": 2, "name": ad, "path": ".github/workflows/" + strings.ToLower(ad) + ".yml",
			"head_sha": hedef, "head_branch": "main", "event": "push", "status": "completed", "conclusion": "success",
			"repository": nesne{"full_name": ornekDepo}, "head_repository": nesne{"full_name": ornekDepo},
		})
		isler := []any{}
		for j, isim := range [][]string{{"checks"}, {"imaj / kanit", "imaj / sandbox"}}[i] {
			isler = append(isler, nesne{"id": id*10 + j, "run_id": id, "run_attempt": 2, "head_sha": hedef, "name": isim, "status": "completed", "conclusion": "success"})
		}
		m[fmt.Sprintf("/actions/runs/%d/attempts/2/jobs", id)] = nesne{"total_count": len(isler), "jobs": isler}
	}
	m["/git/matching-refs/tags/v"] = []any{nesne{"ref": "refs/tags/v1.0.0", "object": nesne{"type": "commit", "sha": strings.Repeat("d", 40)}}}
	m["/releases"] = []any{nesne{"tag_name": "v1.0.0"}}
	m["/actions/runs"] = nesne{"total_count": len(kosular), "workflow_runs": kosular}
	return m
}
