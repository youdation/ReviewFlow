package gitlab

// MRWebhookEvent 是 GitLab "Merge Request Hook" 所需的最小字段集。
type MRWebhookEvent struct {
	ObjectKind string `json:"object_kind"`
	Project    struct {
		ID                int    `json:"id"`
		PathWithNamespace string `json:"path_with_namespace"`
	} `json:"project"`
	ObjectAttributes struct {
		IID            int    `json:"iid"`
		Action         string `json:"action"`
		Title          string `json:"title"`
		URL            string `json:"url"`
		Draft          bool   `json:"draft"`
		WorkInProgress bool   `json:"work_in_progress"`
	} `json:"object_attributes"`
	LastCommit struct {
		ID string `json:"id"`
	} `json:"last_commit"`
	User struct {
		Username string `json:"username"`
	} `json:"user"`
}

// DiffRefs 用于构造 GitLab 行内评论的 position。
type DiffRefs struct {
	BaseSHA  string `json:"base_sha"`
	HeadSHA  string `json:"head_sha"`
	StartSHA string `json:"start_sha"`
}

// Change 是 MR 中单个文件的 diff。
type Change struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	Diff        string `json:"diff"`
	NewFile     bool   `json:"new_file"`
	DeletedFile bool   `json:"deleted_file"`
	RenamedFile bool   `json:"renamed_file"`
}

// MRDetail 来自 GET /projects/:id/merge_requests/:iid/changes。
type MRDetail struct {
	IID            int      `json:"iid"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	WebURL         string   `json:"web_url"`
	State          string   `json:"state"`
	Draft          bool     `json:"draft"`
	WorkInProgress bool     `json:"work_in_progress"`
	SHA            string   `json:"sha"`
	DiffRefs       DiffRefs `json:"diff_refs"`
	Changes        []Change `json:"changes"`
}

// Note 是 MR 上的一条评论。
type Note struct {
	ID     int    `json:"id"`
	Body   string `json:"body"`
	System bool   `json:"system"`
}

// CommitStatus 用于判断 CI 状态。
type CommitStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Position 是 GitLab 行内讨论的位置参数。
type Position struct {
	BaseSHA      string `json:"base_sha"`
	HeadSHA      string `json:"head_sha"`
	StartSHA     string `json:"start_sha"`
	NewPath      string `json:"new_path,omitempty"`
	NewLine      int    `json:"new_line,omitempty"`
	PositionType string `json:"position_type"`
}

type discussionRequest struct {
	Body     string    `json:"body"`
	Position *Position `json:"position,omitempty"`
}
