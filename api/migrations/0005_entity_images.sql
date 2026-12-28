-- Optional image URL for albums and artists (images themselves live in lucos_images).
ALTER TABLE album ADD COLUMN image TEXT;
ALTER TABLE artist ADD COLUMN image TEXT;
