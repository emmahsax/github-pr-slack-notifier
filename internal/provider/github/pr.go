package github

import (
	"context"
	"fmt"

	"github.com/emmahsax/github-pr-slack-notifier/internal/provider"
)

func (c *Client) PullRequest(ctx context.Context, owner, repo string, number int) (*provider.PullRequest, error) {
	var pr provider.PullRequest
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, repo, number)
	if err := c.do(ctx, "GET", path, nil, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

func (c *Client) PullRequestCommits(ctx context.Context, owner, repo string, number int) ([]provider.Commit, error) {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/commits?per_page=100", owner, repo, number)
	return fetchAllPages[provider.Commit](ctx, c, path)
}

func (c *Client) PullRequestReviews(ctx context.Context, owner, repo string, number int) ([]provider.Review, error) {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews?per_page=100", owner, repo, number)
	return fetchAllPages[provider.Review](ctx, c, path)
}

func (c *Client) IssueComments(ctx context.Context, owner, repo string, number int) ([]provider.Comment, error) {
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments?per_page=100", owner, repo, number)
	return fetchAllPages[provider.Comment](ctx, c, path)
}

func (c *Client) ReviewComments(ctx context.Context, owner, repo string, number int) ([]provider.Comment, error) {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/comments?per_page=100", owner, repo, number)
	return fetchAllPages[provider.Comment](ctx, c, path)
}

var _ provider.Client = (*Client)(nil)
