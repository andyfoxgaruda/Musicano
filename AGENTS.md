# Musicano contributor and agent instructions

- Treat GitHub as the central source of truth. Keep main stable and use develop for integration.
- For substantial changes, create a feature branch from develop and open a pull request into develop. Promote reviewed milestones through pull requests into main. Require passing tests before merging to main.
- Make meaningful, atomic commits and push completed, reviewed milestones. Obtain owner approval before force-pushing, performing destructive Git operations, publishing releases, or changing repository visibility.
- Maintain README.md, CHANGELOG.md, ROADMAP.md, AGENTS.md, and IMPLEMENTATION_STATUS.md. Create or update GitHub issues for known bugs and incomplete work.
- Use Semantic Versioning and record user-visible changes under Unreleased before tagging a version.
- Keep credentials, cookies, private music, personal filesystem paths, and API secrets out of tracked files. Use generic deployment examples and GitHub Actions secrets for signing or publishing credentials.
- Keep tools and CI runnable from a clean checkout in local Codex and Codex Cloud. Use repository-relative paths, documented tool versions, and explicit platform requirements.

## Architecture conventions

- Preserve original audio bytes on playback and download paths. Keep audio decoding for analysis separate from playback.
- Use the filesystem as the source of truth for files. Apply scoped library access to REST, WebDAV, OpenSubsonic and discovery. Preserve track IDs and user state when moving files, and use recoverable trash by default.
- Update the OpenAPI contract alongside REST changes and keep the Flutter client on documented routes. Use transactional, versioned writes for shared user state.
- Keep external provider requests explicitly enabled and isolate them from local playback. Record source capability and test evidence before advertising playback support.
- Use generated test audio. Run the Go and Flutter checks listed in `docs/testing.md` and record device-specific limitations in `IMPLEMENTATION_STATUS.md`.
