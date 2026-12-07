load("@rules_img//img:push.bzl", "image_push")

def container_push_official(name, image, component):
    image_push(
        name = name,
        image = image,
        registry = "ghcr.io",
        repository = "bonanzabuild/" + component,
        tag_file = "@com_github_buildbarn_bb_storage//tools:stamped_tags",
        # Don't build container image unless explicitly requested, as
        # building all variants can be time-consuming.
        tags = ["manual"],
    )
