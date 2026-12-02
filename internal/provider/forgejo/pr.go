package forgejo

import (
	"context"
	"fmt"

	sdk "codeberg.org/mvdkleijn/forgejo-sdk/forgejo/v4"
	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
)

func toUser(u *sdk.User) provider.User {
	if u == nil {
		return provider.User{}
	}
	return provider.User{Login: u.UserName}
}

func (c *Client) PullRequest(ctx context.Context, owner, repo string, number int) (*provider.PullRequest, error) {
	pr, _, err := c.sdk.GetPullRequest(owner, repo, int64(number))
	if err != nil {
		return nil, fmt.Errorf("forgejo: get pull request: %w", err)
	}
	return &provider.PullRequest{
		Number:  int(pr.Index),
		Draft:   pr.Draft,
		Merged:  pr.HasMerged,
		Author:  toUser(pr.Poster),
		HTMLURL: pr.HTMLURL,
		Title:   pr.Title,
	}, nil
}

func (c *Client) PullRequestCommits(ctx context.Context, owner, repo string, number int) ([]provider.Commit, error) {
	var all []provider.Commit
	for page := 1; ; page++ {
		commits, resp, err := c.sdk.ListPullRequestCommits(owner, repo, int64(number), sdk.ListPullRequestCommitsOptions{
			ListOptions: sdk.ListOptions{Page: page, PageSize: pageSize},
		})
		if err != nil {
			return nil, fmt.Errorf("forgejo: list pull request commits: %w", err)
		}
		for _, commit := range commits {
			var author *provider.User
			if commit.Author != nil {
				u := toUser(commit.Author)
				author = &u
			}
			all = append(all, provider.Commit{Author: author})
		}
		if resp == nil || resp.NextPage == 0 {
			break
		}
	}
	return all, nil
}

func (c *Client) listReviews(owner, repo string, number int) ([]*sdk.PullReview, error) {
	var all []*sdk.PullReview
	for page := 1; ; page++ {
		reviews, resp, err := c.sdk.ListPullReviews(owner, repo, int64(number), sdk.ListPullReviewsOptions{
			ListOptions: sdk.ListOptions{Page: page, PageSize: pageSize},
		})
		if err != nil {
			return nil, fmt.Errorf("forgejo: list pull request reviews: %w", err)
		}
		all = append(all, reviews...)
		if resp == nil || resp.NextPage == 0 {
			break
		}
	}
	return all, nil
}

// PullRequestReviews' State values come back in Forgejo's own REST casing
// (e.g. "APPROVED"/"REQUEST_CHANGES"), unlike the webhook-derived
// provider.Event.ReviewState's lowercase GitHub-style vocabulary — but
// IsSubscribed (the only caller) never inspects State, only User.Login,
// so this is never relied upon and left untranslated.
func (c *Client) PullRequestReviews(ctx context.Context, owner, repo string, number int) ([]provider.Review, error) {
	reviews, err := c.listReviews(owner, repo, number)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Review, len(reviews))
	for i, r := range reviews {
		out[i] = provider.Review{User: toUser(r.Reviewer), State: string(r.State), Body: r.Body, HTMLURL: r.HTMLURL}
	}
	return out, nil
}

func (c *Client) IssueComments(ctx context.Context, owner, repo string, number int) ([]provider.Comment, error) {
	// ListIssueCommentOptions carries no page/limit fields — Forgejo's API
	// exposes no pagination for this endpoint (only a since/before time
	// filter), so this is always a single request.
	comments, _, err := c.sdk.ListIssueComments(owner, repo, int64(number), sdk.ListIssueCommentOptions{})
	if err != nil {
		return nil, fmt.Errorf("forgejo: list issue comments: %w", err)
	}
	out := make([]provider.Comment, len(comments))
	for i, cm := range comments {
		out[i] = provider.Comment{User: toUser(cm.Poster)}
	}
	return out, nil
}

// ReviewComments has no flat endpoint in Forgejo's API (unlike GitHub's
// "pulls/{pr}/comments"): it lists every review on the PR, then fetches
// each review's own comments and flattens them — an N+1 request cost
// where N is the number of reviews, acceptable for this notifier's
// low-volume, per-event usage. ListPullReviewComments itself takes no
// pagination options, so each review's comments are fetched in one call.
func (c *Client) ReviewComments(ctx context.Context, owner, repo string, number int) ([]provider.Comment, error) {
	reviews, err := c.listReviews(owner, repo, number)
	if err != nil {
		return nil, err
	}

	var all []provider.Comment
	for _, r := range reviews {
		comments, _, err := c.sdk.ListPullReviewComments(owner, repo, int64(number), r.ID)
		if err != nil {
			return nil, fmt.Errorf("forgejo: list review comments for review %d: %w", r.ID, err)
		}
		for _, cm := range comments {
			all = append(all, provider.Comment{User: toUser(cm.Reviewer)})
		}
	}
	return all, nil
}

var _ provider.Client = (*Client)(nil)
