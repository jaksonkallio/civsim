# civilization-simulator
Server mod and web frontend to power "civilization simulation"-style multiplayer servers on Vintage Story.

- `mod/`: the Vintage Story server mod (C#), which reports what players do. See `mod/README.md`.
- `web/`: the Go backend that stores those stats and serves the live site. See `web/README.md`, which also covers building and deploying it with Nix (`flake.nix`).

## Use of AI Statement
I'm an experienced backend engineer that uses Go every day for work, and have been for several years. I have kids and a full-time job so I find AI valuable to iterate on passion projects such as this one in the little free time I have. I do not "vibe code": all AI output is checked thoroughly, unit tested, and I'm very critical/opinionated about code style, cleanliness, and technical correctness.

## License
[MIT](LICENSE), covering both the mod and the web backend. Two third-party pieces keep their own licenses: the icons are from [game-icons.net](https://game-icons.net) (CC BY 3.0, credited on every page of the site), and the vendored [Datastar](https://data-star.dev) script is MIT, with its notice in `web/internal/site/static/datastar.LICENSE.txt`.
