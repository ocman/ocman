package factorymod

import (
	"net/url"

	"github.com/ocman/ocman/internal/factory"
)

type factoryEpicLink struct {
	factory.WorkEpic
	URL string `json:"url"`
}

type factoryIssueLink struct {
	factory.Issue
	URL string `json:"url"`
}

func epicWithURL(epic factory.WorkEpic) factoryEpicLink {
	return factoryEpicLink{epic, "/factory/epics/" + url.PathEscape(epic.ID)}
}

func issuesWithURLs(issues []factory.Issue) []factoryIssueLink {
	if issues == nil {
		return nil
	}
	views := make([]factoryIssueLink, 0, len(issues))
	for _, issue := range issues {
		views = append(views, factoryIssueLink{issue, "/factory/issues/" + url.PathEscape(issue.ID)})
	}
	return views
}
