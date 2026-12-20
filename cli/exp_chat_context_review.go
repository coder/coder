package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mattn/go-isatty"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) chatContextReviewCommand() *serpent.Command {
	var apply bool
	return &serpent.Command{
		Use:   "review <chat>",
		Short: "Review workspace instruction and skill changes for a chat",
		Long: "Show the pinned and candidate versions of changed workspace instructions and skills as escaped text. " +
			"With --apply, confirm the displayed changes to refresh the chat.",
		Middleware: serpent.RequireNArgs(1),
		Options: serpent.OptionSet{{
			Flag:        "apply",
			Description: "Prompt for confirmation and refresh to the reviewed version.",
			Value:       serpent.BoolOf(&apply),
		}},
		Handler: func(inv *serpent.Invocation) error {
			ctx := inv.Context()
			chatID, err := uuid.Parse(inv.Args[0])
			if err != nil {
				return xerrors.Errorf("parse chat ID: %w", err)
			}
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			review, err := client.ReviewChatContext(ctx, chatID)
			if err != nil {
				return xerrors.Errorf("review chat context: %w", err)
			}
			if err := printChatContextReview(bufio.NewWriter(inv.Stdout), review); err != nil {
				return xerrors.Errorf("write context review: %w", err)
			}
			if !apply {
				return nil
			}
			if review.Token == "" || review.UnavailableReason != "" {
				return xerrors.New("the workspace context cannot be applied from this review")
			}
			in, isInputFile := inv.Stdin.(*os.File)
			out, isOutputFile := inv.Stdout.(*os.File)
			if !isInputFile || !isOutputFile || !isatty.IsTerminal(in.Fd()) || !isatty.IsTerminal(out.Fd()) {
				return xerrors.New("--apply requires an interactive terminal for input and output")
			}
			_, err = cliui.Prompt(inv, cliui.PromptOptions{
				Text:      "Apply reviewed context?",
				IsConfirm: true,
				Default:   cliui.ConfirmNo,
			})
			if errors.Is(err, cliui.ErrCanceled) {
				_, err := fmt.Fprintln(inv.Stdout, "Context refresh canceled.")
				return err
			}
			if err != nil {
				return err
			}
			err = client.ApplyChatContextReview(ctx, chatID, codersdk.ApplyChatContextReviewRequest{Token: review.Token})
			if err != nil {
				return xerrors.Errorf("apply reviewed chat context: %w", err)
			}
			_, err = fmt.Fprintf(inv.Stdout, "Refreshed reviewed workspace context for chat %s.\n", chatID)
			return err
		},
	}
}

func printChatContextReview(out *bufio.Writer, review codersdk.ChatContextReview) error {
	if review.UnavailableReason != "" {
		_, _ = fmt.Fprintf(out, "Review unavailable for apply: %s\n", quoteContextReviewText(review.UnavailableReason))
	}
	if len(review.Changes) == 0 && review.UnavailableReason == "" {
		_, _ = fmt.Fprintln(out, "No workspace instruction or skill changes.")
	}
	for _, change := range review.Changes {
		for _, side := range []struct {
			sign     string
			resource *codersdk.ChatContextReviewResource
		}{
			{"-", change.Before},
			{"+", change.After},
		} {
			r := side.resource
			if r == nil {
				continue
			}
			_, _ = fmt.Fprintf(out, "%s %s %s (%s, %d bytes)\n", side.sign,
				quoteContextReviewText(string(r.Kind)), quoteContextReviewText(r.Source),
				quoteContextReviewText(string(r.Status)), r.SizeBytes)
			if r.SourcePath != "" {
				_, _ = fmt.Fprintf(out, "%s Source path %s\n", side.sign, quoteContextReviewText(r.SourcePath))
			}
			if r.PluginName != "" {
				_, _ = fmt.Fprintf(out, "%s Plugin %s\n", side.sign, quoteContextReviewText(r.PluginName))
			}
			if r.SkillName != "" {
				_, _ = fmt.Fprintf(out, "%s Skill %s, description %s\n", side.sign,
					quoteContextReviewText(r.SkillName), quoteContextReviewText(r.SkillDescription))
			}
			for line := range strings.SplitAfterSeq(string(r.Content), "\n") {
				if line != "" {
					_, _ = fmt.Fprintf(out, "%s %s\n", side.sign, quoteContextReviewText(line))
				}
			}
		}
	}
	return out.Flush()
}

func quoteContextReviewText(value string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	for len(value) > 0 {
		r, size := utf8.DecodeRuneInString(value)
		switch {
		case r == utf8.RuneError && size == 1:
			_, _ = fmt.Fprintf(&quoted, "\\x%02x", value[0])
		case unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r),
			unicode.Is(unicode.Variation_Selector, r),
			unicode.IsSpace(r) && r > ' ':
			if r <= 0xffff {
				_, _ = fmt.Fprintf(&quoted, "\\u%04x", r)
			} else {
				_, _ = fmt.Fprintf(&quoted, "\\U%08x", r)
			}
		case unicode.IsGraphic(r) && r != '"' && r != '\\':
			quoted.WriteRune(r)
		default:
			escaped := strconv.Quote(string(r))
			quoted.WriteString(escaped[1 : len(escaped)-1])
		}
		value = value[size:]
	}
	quoted.WriteByte('"')
	return quoted.String()
}
